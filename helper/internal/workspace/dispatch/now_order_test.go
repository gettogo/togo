package dispatch

import (
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/wire/workspace"
	"github.com/gettogo/togo/helper/internal/workspace/store"
)

// A turn and a question come and go after the writer's first look: at the
// selection, right after the claim, or with the text pasted before Enter.
// The check before every key sees it, and the send is not entered.
func TestUnseenTurnStopsTheSendAtEveryCheck(t *testing.T) {
	for _, at := range []string{"select", "claimed", "staged"} {
		t.Run(at, func(t *testing.T) {
			c := &cut{}
			r := newRig(t, false, c.wrap)
			moved := func() { r.bind.b.Events += 2 }
			switch at {
			case "select":
				c.selecting = moved
			case "claimed":
				c.claimed = moved
			case "staged":
				r.bind.check = func() {
					if r.Term.Line() == "old" {
						r.bind.check = nil
						moved()
					}
				}
			}
			_, _, err := r.lane.Submit(t.Context(), "owner", "old", "now", "old")
			if r.bind.b.Events == 0 {
				t.Fatal("missed cut", err)
			}
			if got := r.Term.Submitted(); len(got) != 0 {
				t.Fatal("sent after unseen turn", got, err)
			}
		})
	}
}

// The store takes a waiting send back itself when a real question comes
// in. The lane lets go of it as if it had withdrawn it, and once the
// question is answered a fresh send goes.
func TestSendTheStoreTookBackFreesTheLane(t *testing.T) {
	r, f, s, l := waitRig(t)
	ctx := t.Context()
	l.writing.Lock()
	got := sendNow(t, s, "old", "old")
	run := store.RunUpdate{Native: store.MadeUpRun("q1"), Phase: "waiting", StartedAt: time.Now()}
	q := store.RequestUpdate{RunNative: run.Native, Native: "q1", Question: "Continue?", ResponseMode: "live", State: "open", Action: workspace.Action{Kind: "question"}, Choices: []workspace.Choice{{ID: "y", Label: "Yes"}}}
	read := func() error {
		return r.db.RecordReading(ctx, store.Reading{ConversationID: "chat", Runs: []store.RunUpdate{run}, Requests: []store.RequestUpdate{q}})
	}
	if err := read(); err != nil {
		l.writing.Unlock()
		t.Fatal(err)
	}
	b := r.bind.b
	b.Events += 2
	b.OpenRequests = []string{"q1"}
	b.ActiveRun = run.Native
	f.set(b)
	l.writing.Unlock()
	r.waitStatus(t, "old", "withdrawn")
	until := time.Now().Add(2 * time.Second)
	for l.lookup(got.MessageID) != nil && time.Now().Before(until) {
		time.Sleep(time.Millisecond * 10)
	}
	if l.lookup(got.MessageID) != nil {
		t.Error("withdrawn now still in lane")
	}
	run.Phase, run.EndedAt = "completed", time.Now()
	q.State = "answered"
	if err := read(); err != nil {
		t.Fatal(err)
	}
	b.OpenRequests, b.ActiveRun = nil, ""
	b.Events += 2
	f.set(b)
	sendNow(t, s, "fresh", "fresh")
	r.waitStatus(t, "fresh", "applied")
	if got := r.Term.Submitted(); !slices.Equal(got, []string{"fresh"}) {
		t.Fatal(got)
	}
}

// While a send waits, a second one is refused, and a send the person
// takes back or whose agent is relaunched is never typed.
func TestWaitingSendTakenBackOrRelaunchedIsNotTyped(t *testing.T) {
	for _, at := range []string{"withdraw", "relaunch"} {
		t.Run(at, func(t *testing.T) {
			r, f, s, l := waitRig(t)
			ctx := t.Context()
			l.writing.Lock()
			got := sendNow(t, s, "one", "one")
			other, err := s.Command(ctx, "other", "two", store.Send{ConversationID: "chat", Generation: "g", Mode: "now", Content: &store.Content{Text: "two"}})
			if err != nil || other.State != "refused" {
				t.Error(other, err)
			}
			if at == "withdraw" {
				if _, handled, err := l.Stop(ctx, got.MessageID); !handled || err != nil {
					t.Error(handled, err)
				}
			} else {
				b := r.bind.b
				b.Generation = "g2"
				b.Incarnation.PID++
				f.set(b)
			}
			l.writing.Unlock()
			time.Sleep(700 * time.Millisecond)
			if got := r.Term.Submitted(); len(got) != 0 {
				t.Fatal(got)
			}
		})
	}
}

// A last look that takes until after the bound starts no delivery.
func TestWaitStartsNoDeliveryPastItsBound(t *testing.T) {
	r := newRig(t, false, nil)
	r.lane.writing.Lock()
	calls := 0
	r.bind.check = func() {
		calls++
		if calls == 2 {
			time.Sleep(nowPatience + 200*time.Millisecond)
			r.lane.writing.Unlock()
		}
	}
	_, _, err := r.lane.Submit(t.Context(), "owner", "late", "now", "late")
	if calls < 2 {
		t.Fatal("missed cut", err)
	}
	if got := r.Term.Submitted(); len(got) != 0 {
		t.Fatal("started delivery after wait expired", got, err)
	}
}

// A queued terminal command is entered, but the acknowledgement of Enter
// is lost: the store records the terminal result as withdrawn before the
// writer lets go of it. A Stop in that gap cancelled nothing and must not
// answer that it did.
func TestStopAfterALostEnterReportsNoCancel(t *testing.T) {
	ctx := t.Context()
	r := newRig(t, false, nil)
	r.bind.b.ActiveRun = "busy"
	receipt, _, err := r.lane.Submit(ctx, "owner", "cmd", "queue", "/status")
	if err != nil {
		t.Fatal(err)
	}
	p := r.lane.lookup(receipt.MessageID)
	if p == nil {
		t.Fatal("no queued projection")
	}
	r.bind.b.ActiveRun = ""
	checked := false
	r.Term.OnSubmit = func(text string) {
		if err := r.db.RecordDispatch(ctx, p.effect, store.TerminalFailed); err != nil {
			t.Fatal(err)
		}
		res, handled, err := r.lane.Stop(ctx, receipt.MessageID)
		checked = true
		if err == nil && handled && res.Result == harness.ResultApplied && !slices.Contains(r.Term.KeysSent(), "Escape") {
			t.Errorf("reported taken back after Enter: sent=%q keys=%q", r.Term.Submitted(), r.Term.KeysSent())
		}
	}
	err = r.lane.Step(ctx)
	if !checked {
		t.Fatal("missed after Enter", err)
	}
}

// A prompt's receipt says applied and no turn runs: that is all a person
// can see, so a prompt sent now goes, also while the lane has yet to let
// go of the first one.
func TestNowSendRightAfterAnAppliedReceiptIsTaken(t *testing.T) {
	c := &cut{}
	r := newRig(t, false, c.wrap)
	ctx := t.Context()
	proved, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	c.proved = func() { once.Do(func() { close(proved); <-release }) }
	first := make(chan error, 1)
	go func() {
		_, _, err := r.lane.Submit(ctx, "person", "one", "now", "first")
		first <- err
	}()
	<-proved
	if got, err := r.db.ReadReceipt(ctx, "one"); err != nil || got.State != "applied" {
		t.Fatal(got, err)
	}
	time.AfterFunc(300*time.Millisecond, func() { close(release) })
	if _, _, err := r.lane.Submit(ctx, "person", "two", "now", "second"); err != nil {
		t.Errorf("refused after the first was applied: %v", err)
	}
	if err := <-first; err != nil {
		t.Fatal(err)
	}
	if got := r.Term.Submitted(); !slices.Equal(got, []string{"first", "second"}) {
		t.Errorf("typed %q", got)
	}
}
