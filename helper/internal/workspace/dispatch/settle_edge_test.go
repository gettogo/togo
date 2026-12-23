package dispatch

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/wire/workspace"
	"github.com/gettogo/togo/helper/internal/workspace/store"
	"github.com/gettogo/togo/helper/internal/workspace/terminal"
)

// gateRig is a lane whose every look the test decides (bind.check), with
// both ways in. Nothing else looks at the binding.
func gateRig(t *testing.T) (*rig, *Service) {
	t.Helper()
	r := newRig(t, false, nil)
	r.bind.b.Identity = "agent"
	ctx, cancel := context.WithCancel(t.Context())
	s := &Service{ctx: ctx, cancel: cancel, db: r.db, engine: r.Engine, bind: r.bind, boot: time.Now(), changed: make(chan struct{}),
		lanes: map[string]*entry{"chat": {Ready: Ready{ConversationID: "chat", Generation: "g"}, cancel: func() {}, lane: r.lane, since: time.Now()}}}
	t.Cleanup(s.Close)
	return r, s
}

// hold puts a claimed, unproved prompt in the lane.
func hold(l *Lane) {
	p := &projection{item: harness.Item{ID: "held"}, effect: "held"}
	p.claimed.Store(true)
	l.mu.Lock()
	l.items["held"] = p
	l.mu.Unlock()
}

func letGo(l *Lane) {
	l.mu.Lock()
	delete(l.items, "held")
	l.mu.Unlock()
}

// admits sends through one way in and says whether the gate took it.
func admits(ctx context.Context, s *Service, l *Lane, way, mode string) (bool, error) {
	var got workspace.Receipt
	var err error
	if way == "phone" {
		got, _, err = l.accept(ctx, "owner", "two", mode, "two", nil)
	} else {
		got, err = s.Command(ctx, "owner", "two", store.Send{ConversationID: "chat", Generation: "g", Mode: mode, Content: &store.Content{Text: "two"}})
	}
	return err == nil && got.State == "accepted", err
}

// The first look is behind the agent. What the entries still to be read
// turn out to hold decides: the end of the turn that look showed, or the
// lane's own prompt's turn, lets the send go; anything else is something
// its sender did not see.
func TestEntriesReadDuringTheWaitDecideWhetherTheSendGoes(t *testing.T) {
	for _, c := range []struct {
		name  string
		shown string // the turn running in the first look
		own   string // the prompt the lane entered last
		after uint64 // events in the first complete look, from 4
		last  terminal.TurnCount
		goes  bool
	}{
		{name: "no turn", after: 4, goes: true},
		{name: "end of the shown turn", shown: "t1", after: 5, last: terminal.TurnCount{Native: "t1", First: 4, Count: 2}, goes: true},
		{name: "own prompt's turn", own: "m1", after: 6, last: terminal.TurnCount{Native: "t1", Prompt: "m1", First: 5, Count: 2}, goes: true},
		{name: "own prompt's turn, first read as over", own: "m1", after: 5, last: terminal.TurnCount{Native: "t1", Prompt: "m1", First: 5, Count: 1}, goes: true},
		{name: "own prompt's turn ran again", own: "m1", after: 8, last: terminal.TurnCount{Native: "t1", Prompt: "m1", First: 5, Count: 4}},
		{name: "another turn", after: 6, last: terminal.TurnCount{Native: "t2", Prompt: "m2", First: 5, Count: 2}},
		{name: "another turn, own prompt unseen", own: "m1", after: 6, last: terminal.TurnCount{Native: "t2", Prompt: "m2", First: 5, Count: 2}},
		{name: "a question", after: 6},
		{name: "end of the shown turn and another", shown: "t1", after: 7, last: terminal.TurnCount{Native: "t2", First: 6, Count: 2}},
		{name: "a question in the shown turn", shown: "t1", after: 7, last: terminal.TurnCount{Native: "t1", First: 4, Count: 2}},
		{name: "shown turn ran again", shown: "t1", after: 7, last: terminal.TurnCount{Native: "t1", First: 4, Count: 4}},
	} {
		for _, way := range []string{"phone", "workspace"} {
			t.Run(c.name+"/"+way, func(t *testing.T) {
				r, s := gateRig(t)
				b := &r.bind.b
				b.Events, b.ActiveRun, b.Pending, b.Complete, b.Passing = 4, c.shown, 2, false, true
				if c.own != "" {
					r.lane.own = ownEntry{prompt: c.own, conv: "chat", gen: "g", events: 4}
				}
				looks := 0
				r.bind.check = func() {
					if looks++; looks == 2 {
						b.Events, b.LastTurn = c.after, c.last
						b.ActiveRun, b.Pending, b.Complete, b.Passing = "", 0, true, false
					}
				}
				if took, err := admits(t.Context(), s, r.lane, way, "now"); took != c.goes {
					t.Fatal("accepted", took, err)
				}
			})
		}
	}
}

// The last look ends past the bound and shows the lane free, but not an
// agent that is still as it was. The look before it does not count.
func TestTheLastLookOfTheWaitDecides(t *testing.T) {
	for _, c := range []struct {
		name   string
		change func(*Binding)
	}{
		{"waits unknown", func(b *Binding) { b.Unsure = true }},
		{"a turn came and went", func(b *Binding) { b.Events += 2 }},
		{"look unfinished", func(b *Binding) { b.Complete, b.Passing = false, true }},
	} {
		for _, way := range []string{"phone", "workspace"} {
			t.Run(c.name+"/"+way, func(t *testing.T) {
				r, s := gateRig(t)
				hold(r.lane)
				end := time.Now().Add(settlePatience - 300*time.Millisecond)
				r.bind.check = func() {
					if time.Now().After(end) {
						r.bind.check = nil
						time.Sleep(400 * time.Millisecond)
						c.change(&r.bind.b)
						letGo(r.lane)
					}
				}
				if took, err := admits(t.Context(), s, r.lane, way, "now"); took {
					t.Fatal("accepted on an old look", err)
				}
			})
		}
	}
}

// A caller that gives up while it waits for the gate, or at it, leaves
// with its own error. The lane goes on serving everyone else.
func TestCallerThatLeavesDuringTheWaitKeepsTheLane(t *testing.T) {
	for _, at := range []string{"behind the wait", "in the wait"} {
		for _, way := range []string{"phone", "workspace"} {
			t.Run(at+"/"+way, func(t *testing.T) {
				r, s := gateRig(t)
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				mode := "now"
				if at == "behind the wait" {
					mode = "queue"
					r.lane.admit.Lock()
					time.AfterFunc(200*time.Millisecond, func() { cancel(); r.lane.admit.Unlock() })
				} else {
					hold(r.lane)
					looks := 0
					r.bind.check = func() {
						if looks++; looks == 3 {
							cancel()
							letGo(r.lane)
						}
					}
				}
				if took, err := admits(ctx, s, r.lane, way, mode); took || !errors.Is(err, context.Canceled) {
					t.Error("answered", took, err)
				}
				if !r.lane.current() {
					t.Fatal("the lane was given up")
				}
				r.bind.check = nil
				if took, err := admits(t.Context(), s, r.lane, way, "now"); !took {
					t.Fatal("the next send was refused", err)
				}
			})
		}
	}
}

// The helper restarts after the first prompt was entered: with its proof
// stored and the lane yet to let go of it, before its reply is written, or
// with no reply at all. The next prompt goes once, or is refused.
func TestNowSendAfterARestartInTheGap(t *testing.T) {
	for _, at := range []string{"proved", "reply after", "unproved"} {
		t.Run(at, func(t *testing.T) {
			ctx := t.Context()
			c := &cut{}
			r := newRig(t, false, c.wrap)
			proved, release := make(chan struct{}), make(chan struct{})
			c.proved = func() { close(proved); <-release }
			write := r.Term.OnSubmit
			r.Term.OnSubmit = nil
			rec, _, err := r.lane.Submit(ctx, "owner", "one", "now", "one")
			if err != nil || rec.State != "accepted" || rec.Reason != store.AwaitingAgent {
				t.Fatal(rec.State, rec.Reason, err)
			}
			r.Term.OnSubmit = write
			if at == "proved" {
				write("one")
				select {
				case <-proved:
				case <-time.After(10 * time.Second):
					t.Fatal("missed proof")
				}
				if n := len(r.lane.items); n != 1 {
					t.Fatal("not in the gap: items", n)
				}
			}
			r.lane.Handback()
			if err := r.db.Close(); err != nil {
				t.Fatal(err)
			}
			close(release)
			db, err := store.Open(ctx, r.opts)
			if err != nil {
				t.Fatal(err)
			}
			r.db = db
			if n, err := db.Recover(ctx); n != 0 || err != nil {
				t.Fatal(n, err)
			}
			f := &testRoster{}
			f.set(r.bind.b)
			s := Start(ctx, db, r.Engine, f, f)
			t.Cleanup(s.Close)
			l := waitForLane(t, s, "chat")
			if at == "reply after" {
				time.Sleep(2 * time.Second) // Past the reader's short pauses.
				write("one")
			}
			want := []string{"one"}
			if refused := second(t, s, l, "workspace"); refused != (at == "unproved") {
				t.Fatal("refused", refused)
			} else if !refused {
				want = append(want, "two")
				r.waitStatus(t, "two", "applied")
			} else {
				write("one")
			}
			// A reader that is stuck fails here; one on a slow machine does not.
			for end := time.Now().Add(30 * time.Second); ; time.Sleep(25 * time.Millisecond) {
				if got, err := db.ReadReceipt(ctx, "one"); err != nil || time.Now().After(end) {
					t.Fatal(got.State, got.Reason, err)
				} else if got.State == "applied" {
					break
				}
			}
			time.Sleep(500 * time.Millisecond)
			if got := r.Term.Submitted(); !slices.Equal(got, want) {
				t.Fatal("typed", got)
			}
		})
	}
}
