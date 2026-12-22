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

func TestSecondQueuedPromptWaitsForTheFirstTurnToBeRead(t *testing.T) {
	for agent, end := range map[string]string{"pi": `"role":"assistant"`, "claude": "turn_duration"} {
		t.Run(agent, func(t *testing.T) {
			ctx := t.Context()
			var r *rig
			if agent == "pi" {
				r = newRig(t, false, nil)
			} else {
				r = claudeRig(t, false)
			}
			release := r.holdRecords(t, `"first"`, end)
			// The first turn is read right after the second text is in.
			r.Term.OnPaste = func(text string) {
				if text == longPrompt {
					release[0]()
					r.waitWorking(t)
				}
			}
			queueTwo(t, r)
			r.wantHeld(t)
			release[0]()
			r.waitWorking(t)
			r.wantHeld(t)
			release[1]()
			r.waitWork(t, false)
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
			if !errors.Is(err, errEditor) || !errors.As(err, &told) || told.Detail != store.WorkingTextCleared {
				t.Fatal(err)
			}
			r.wantReceipt(t, "x", "withdrawn", store.WorkingTextCleared)
			if !strings.HasSuffix(r.notice(t, store.WorkingTextCleared), longPrompt) {
				t.Fatal("the notice lost some of the prompt")
			}
			if r.Term.Line() != "" || !slices.Equal(r.Term.KeysSent(), []string{"C-u"}) {
				t.Fatal(r.Term.Line(), r.Term.KeysSent())
			}
			// It is not tried again by itself. The person's own retry goes once.
			release[0]()
			r.waitTurnEnd(t, "typed at the desk")
			r.Term.OnPaste = nil
			if err := r.lane.Step(ctx); !errors.Is(err, harness.ErrBusy) || r.enters() != 0 {
				t.Fatal(err, r.Term.Log())
			}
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
	queueTwo(t, r)
	r.waitTurnEnd(t, "first")
	if !r.lane.unread.until.IsZero() {
		t.Fatal("the wait began before anything waited")
	}
	path := r.log.Main()
	if err := os.Rename(path, path+".away"); err != nil {
		t.Fatal(err)
	}
	err := r.lane.settled(ctx, &projection{})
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
			queueTwo(t, r)
			r.wantHeld(t)
			process := r.bind.b.Incarnation
			switch how {
			case "time":
				r.lane.unread.until = time.Now()
			case "file replaced":
				path := r.log.Main()
				old, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path+".new", old, 0o600); err != nil {
					t.Fatal(err)
				}
				if err := os.Rename(path+".new", path); err != nil {
					t.Fatal(err)
				}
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
			r.wantReceipt(t, "two", "withdrawn", store.TurnUnread)
			if !strings.HasSuffix(r.notice(t, store.TurnUnread), longPrompt) {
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
	r.lane.unread.until = time.Now()
	if rec, _, err := r.lane.Submit(ctx, "u", "three", "now", "third"); err != nil || rec.State != "applied" {
		t.Fatal(rec, err)
	}
	if !slices.Equal(r.Term.Submitted(), []string{"first", "third"}) || r.enters() != 2 {
		t.Fatal(r.Term.Submitted())
	}
}

// Someone types at the desk while a turn starts under a pasted prompt.
func TestDeskTypingWhenATurnStartsUnderThePrompt(t *testing.T) {
	for _, desk := range []string{"adds", "replaces", "same words", "two lines"} {
		t.Run(desk, func(t *testing.T) {
			ctx := t.Context()
			r := newRig(t, false, nil)
			r.holdRecords(t, `"role":"assistant"`)
			text, left := "mine", ""
			if desk == "two lines" {
				text, left = "mine\ntoo", "mine\ntoo"
			}
			seen := false
			r.bind.check = func() {
				if r.Term.Line() != text || seen {
					return
				}
				seen = true
				if err := r.log.Append(sessiongen.Turn{Prompt: "typed at the desk", Say: 5}); err != nil {
					t.Error(err)
				}
				r.waitWorking(t)
				var typed string
				switch desk {
				case "adds":
					typed, left = " and more", "mine and more"
				case "replaces":
					typed, left = "theirs", "theirs"
				case "same words":
					typed = "mine"
				default:
					return
				}
				if desk != "adds" {
					if err := r.Term.Keys(ctx, r.ID, "C-u"); err != nil {
						t.Error(err)
					}
				}
				if err := r.Term.TypeKeys(ctx, r.ID, typed); err != nil {
					t.Error(err)
				}
			}
			_, _, err := r.lane.Submit(ctx, "u", "x", "now", text)
			if !seen || !errors.Is(err, errEditor) || r.enters() != 0 || r.Term.Line() != left {
				t.Fatalf("err=%v line=%q keys=%q", err, r.Term.Line(), r.Term.KeysSent())
			}
			want := store.WorkingTextLeft
			if left == "" {
				want = store.WorkingTextCleared
			}
			r.wantReceipt(t, "x", "withdrawn", want)
			if !strings.HasSuffix(r.notice(t, want), text) {
				t.Fatal("the notice lost the prompt")
			}
		})
	}
}
