package dispatch

import (
	"bytes"
	"errors"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/engine"
	"github.com/gettogo/togo/helper/internal/harness/sessiongen"
	"github.com/gettogo/togo/helper/internal/workspace/store"
)

// holdRecords keeps the chat from reading a live record that has one of
// the parts, and everything after it, until that part is released.
func (r *rig) holdRecords(t *testing.T, gates ...string) (release []func()) {
	t.Helper()
	open := make([]chan struct{}, len(gates))
	for i := range gates {
		open[i] = make(chan struct{})
		release = append(release, sync.OnceFunc(func() { close(open[i]) }))
		t.Cleanup(release[i])
	}
	r.SetBeforeRecord(func(raw []byte) {
		for i, part := range gates {
			if bytes.Contains(raw, []byte(part)) {
				<-open[i]
			}
		}
	})
	return release
}

func (r *rig) waitWorking(t *testing.T) { t.Helper(); r.waitWork(t, true) }

func (r *rig) waitWork(t *testing.T, working bool) {
	t.Helper()
	for until := time.Now().Add(30 * time.Second); r.Read().Mission.Summary.Working != working; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(until) {
			t.Fatal("the chat never showed working =", working)
		}
	}
}

func (r *rig) enters() int {
	n := 0
	for _, k := range r.Term.KeysSent() {
		if k == "Enter" {
			n++
		}
	}
	return n
}

// notice finds the one notice of a prompt that was not sent.
func (r *rig) notice(t *testing.T, reason string) string {
	t.Helper()
	var found []string
	for _, it := range r.Read().Items {
		if it.Notice != nil && strings.HasPrefix(it.Notice.Text, reason) {
			found = append(found, it.Notice.Text)
		}
	}
	if len(found) != 1 {
		t.Fatalf("%d notices say %q", len(found), reason)
	}
	return found[0]
}

func (r *rig) wantReceipt(t *testing.T, id, state, reason string) {
	t.Helper()
	got, err := r.db.ReadReceipt(t.Context(), id)
	if err != nil || got.State != state || got.Reason != reason {
		t.Fatalf("%s: state=%s reason=%q err=%v", id, got.State, got.Reason, err)
	}
}

var longPrompt = strings.Repeat("words ", 50) + "end"

// queueTwo queues two prompts while the agent works and delivers the
// first. The chat has not read its turn; the agent's record has it.
func queueTwo(t *testing.T, r *rig) {
	t.Helper()
	ctx := t.Context()
	r.bind.b.ActiveRun = "busy"
	for _, q := range [][2]string{{"one", "first"}, {"two", longPrompt}} {
		if _, _, err := r.lane.Submit(ctx, "u", q[0], "queue", q[1]); err != nil {
			t.Fatal(err)
		}
	}
	r.bind.b.ActiveRun = ""
	if err := r.lane.Step(ctx); err != nil {
		t.Fatal(err)
	}
	r.wantReceipt(t, "one", "applied", "")
}

func (r *rig) wantHeld(t *testing.T) {
	t.Helper()
	if err := r.lane.Step(t.Context()); !errors.Is(err, harness.ErrBusy) {
		t.Fatal("the second prompt did not wait:", err)
	}
	if got := r.Term.Pasted(); !slices.Equal(got, []string{"first"}) || r.Term.Line() != "" {
		t.Fatal("touched the input line", got)
	}
}

// waitSeen waits until the chat has the agent's own record of a prompt.
func (r *rig) waitSeen(t *testing.T, text string) {
	t.Helper()
	for until := time.Now().Add(30 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		for _, it := range r.Read().Items {
			if it.User != nil && it.User.Text == text && it.TurnID != "" {
				return
			}
		}
		if time.Now().After(until) {
			t.Fatal("the chat never showed", text)
		}
	}
}

func TestSecondQueuedPromptWaitsForTheFirstTurnToBeRead(t *testing.T) {
	const enqueued, started = "session.inbox.enqueued", "session.execution.started"
	for name, gates := range map[string][]string{
		"pi":     {`"first"`, `"role":"assistant"`},
		"claude": {`"first"`, "turn_duration"},
		// The prompt and the start of its turn are two events.
		"opencode": {enqueued, started, "session.execution.succeeded"},
	} {
		for _, handback := range []bool{false, true} {
			if handback {
				name += "/handed back"
			}
			t.Run(name, func(t *testing.T) {
				ctx := t.Context()
				var r *rig
				switch strings.TrimSuffix(name, "/handed back") {
				case "pi":
					r = newRig(t, false, nil)
				case "claude":
					r = claudeRig(t, false)
				default:
					r = openCodeRig(t, new(cut))
				}
				release := r.holdRecords(t, gates...)
				last := len(gates) - 1
				// The first turn starts for the chat once the second text is in.
				r.Term.OnPaste = func(text string) {
					if text == longPrompt {
						for _, open := range release[:last] {
							open()
						}
						r.waitWorking(t)
					}
				}
				queueTwo(t, r)
				r.wantHeld(t)
				if handback {
					// The same agent process and the same queue.
					r.lane.Handback()
					lane, err := Attach(ctx, true, r.Engine, r.db, r.bind, "chat")
					if err != nil {
						t.Fatal(err)
					}
					defer lane.Handback()
					r.lane = lane
					r.wantHeld(t)
				}
				for i, open := range release {
					open()
					switch {
					case i == last:
						r.waitWork(t, false)
						continue
					case i == last-1:
						r.waitWorking(t)
					default:
						r.waitSeen(t, "first")
					}
					r.wantHeld(t)
				}
				r.Term.OnPaste = nil
				if err := r.lane.Step(ctx); err != nil {
					t.Fatal(err)
				}
				r.waitStatus(t, "two", "applied")
				if !slices.Equal(r.Term.Submitted(), []string{"first", longPrompt}) || r.enters() != 2 {
					t.Fatal(r.Term.Submitted(), r.enters())
				}
			})
		}
	}
}

func TestATurnThatStartsAfterThePasteStopsEnter(t *testing.T) {
	for _, mode := range []string{"now", "queue", "drained"} {
		t.Run(mode, func(t *testing.T) {
			ctx := t.Context()
			r := newRig(t, false, nil)
			release := r.holdRecords(t, `"role":"assistant"`)
			r.Term.OnPaste = func(string) {
				if err := r.log.Append(sessiongen.Turn{Prompt: "typed at the desk", Say: 5}); err != nil {
					t.Error(err)
				}
				r.waitWorking(t)
			}
			var err error
			if mode == "drained" {
				r.bind.b.ActiveRun = "busy"
				if _, _, err := r.lane.Submit(ctx, "u", "x", "queue", longPrompt); err != nil {
					t.Fatal(err)
				}
				r.bind.b.ActiveRun = ""
				err = r.lane.Step(ctx)
			} else {
				_, _, err = r.lane.Submit(ctx, "u", "x", mode, longPrompt)
			}
			var told *harness.FallbackError
			if !errors.Is(err, errEditor) || !errors.As(err, &told) || told.Detail != store.WorkingTextLeft {
				t.Fatal(err)
			}
			r.wantReceipt(t, "x", "withdrawn", store.WorkingTextLeft)
			if !strings.HasSuffix(r.notice(t, store.WorkingTextLeft), longPrompt) {
				t.Fatal("the notice lost some of the prompt")
			}
			if r.Term.Line() != longPrompt || len(r.Term.KeysSent()) != 0 {
				t.Fatal(r.Term.Line(), r.Term.KeysSent())
			}
			// It is not tried again by itself. The person's own retry goes once.
			release[0]()
			r.waitTurnEnd(t, "typed at the desk")
			r.Term.OnPaste = nil
			if err := r.lane.Step(ctx); !errors.Is(err, harness.ErrBusy) || r.enters() != 0 {
				t.Fatal(err, r.Term.Log())
			}
			// While the text sits there the next send is told what to do.
			for _, next := range []string{"now", "queue"} {
				_, err := r.Engine.Send(ctx, harness.SendRequest{Session: r.ID, Mode: next, Text: "next"})
				if !errors.As(err, &told) || told.Detail != engine.LeftoverText || len(r.Term.Pasted()) != 1 || r.Term.Line() != longPrompt {
					t.Fatal(next, err, r.Term.Log())
				}
			}
			r.deskClears()
			if rec, _, err := r.lane.Submit(ctx, "u", "again", "now", longPrompt); err != nil || rec.State != "applied" {
				t.Fatal(rec, err)
			}
			if !slices.Equal(r.Term.Submitted(), []string{longPrompt}) || r.enters() != 1 {
				t.Fatal(r.Term.Submitted())
			}
		})
	}
}

// A look that fails once after a long turn costs a queued prompt nothing:
// the wait is counted from there, not from when the turn began.
func TestTheWaitCountsFromTheFirstLook(t *testing.T) {
	ctx := t.Context()
	r := newRig(t, false, nil)
	r.lane.patience = 100 * time.Millisecond
	queueTwo(t, r)
	r.waitTurnEnd(t, "first") // takes longer than the wait may
	path := r.log.Main()
	if err := os.Rename(path, path+".away"); err != nil {
		t.Fatal(err)
	}
	err := r.lane.settled(ctx, &projection{}, "")
	if back := os.Rename(path+".away", path); back != nil {
		t.Fatal(back)
	}
	if !errors.Is(err, errUnread) {
		t.Fatal(err)
	}
	for until := time.Now().Add(10 * time.Second); ; time.Sleep(25 * time.Millisecond) {
		if err = r.lane.Step(ctx); err == nil {
			break
		}
		if !errors.Is(err, harness.ErrBusy) || time.Now().After(until) {
			t.Fatal(err)
		}
	}
	if !slices.Equal(r.Term.Submitted(), []string{"first", longPrompt}) || r.enters() != 2 {
		t.Fatal(r.Term.Submitted())
	}
}

// Whatever ends the wait, the second prompt is never typed into what is
// there by then, never typed later, and its text stays readable.
func TestAWaitThatEndsUnreadTypesNothing(t *testing.T) {
	for _, how := range []string{"time", "file replaced", "agent replaced"} {
		t.Run(how, func(t *testing.T) {
			ctx := t.Context()
			r := newRig(t, false, nil)
			release := r.holdRecords(t, `"first"`)
			if how == "time" {
				r.lane.patience = time.Nanosecond
			}
			queueTwo(t, r)
			r.wantHeld(t)
			reason := store.TurnUnread
			process := r.bind.b.Incarnation
			switch how {
			case "file replaced":
				r.replaceRecord(t)
				reason = store.RecordReplaced
			case "agent replaced":
				r.bind.b.Incarnation.PID++
			}
			err := r.lane.Step(ctx)
			if how == "agent replaced" {
				// Not this lane's agent: nothing is decided for it here.
				if !errors.Is(err, harness.ErrBusy) || len(r.Term.Pasted()) != 1 {
					t.Fatal(err, r.Term.Pasted())
				}
				r.bind.b.Incarnation = process
				r.wantHeld(t)
				return
			}
			if !errors.Is(err, errNotRead) || errors.Is(err, harness.ErrBusy) {
				t.Fatal(err)
			}
			r.wantReceipt(t, "two", "withdrawn", reason)
			if !strings.HasSuffix(r.notice(t, reason), longPrompt) {
				t.Fatal("the notice lost some of the prompt")
			}
			// The turn ends after the wait did.
			release[0]()
			r.waitTurnEnd(t, "first")
			if err := r.lane.Step(ctx); !errors.Is(err, harness.ErrBusy) {
				t.Fatal(err)
			}
			if !slices.Equal(r.Term.Pasted(), []string{"first"}) || r.enters() != 1 {
				t.Fatal(r.Term.Log())
			}
		})
	}
}

// A "now" send right behind a prompt waits its own time and says why.
func TestNowSendBehindAnUnreadTurnSaysWhy(t *testing.T) {
	ctx := t.Context()
	r := newRig(t, false, nil)
	r.lane.patience = nowPatience + time.Second
	r.holdRecords(t, `"first"`)
	if rec, _, err := r.lane.Submit(ctx, "u", "one", "now", "first"); err != nil || rec.State != "applied" {
		t.Fatal(rec, err)
	}
	_, _, err := r.lane.Submit(ctx, "u", "two", "now", "second")
	if !errors.Is(err, errNotRead) || err.Error() != store.TurnUnread {
		t.Fatal(err)
	}
	r.wantReceipt(t, "two", "withdrawn", store.TurnUnread)
	if !slices.Equal(r.Term.Pasted(), []string{"first"}) {
		t.Fatal(r.Term.Pasted())
	}
	// Once the wait is over for good, a new send is the person's decision.
	time.Sleep(2 * time.Second)
	if rec, _, err := r.lane.Submit(ctx, "u", "three", "now", "third"); err != nil || rec.State != "applied" {
		t.Fatal(rec, err)
	}
	if !slices.Equal(r.Term.Submitted(), []string{"first", "third"}) || r.enters() != 2 {
		t.Fatal(r.Term.Submitted())
	}
}
