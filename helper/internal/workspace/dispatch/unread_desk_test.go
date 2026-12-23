package dispatch

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/enginetest"
	"github.com/gettogo/togo/helper/internal/harness/sessiongen"
	"github.com/gettogo/togo/helper/internal/workspace/store"
)

// deskClears empties the input line without a key of this helper's.
func (r *rig) deskClears() {
	view := enginetest.Screen{}
	switch r.lane.initial.Agent {
	case "opencode":
		view = openCodeScreen()
	case "claude":
		view = r.Term.MustCapture("harness/engine/testdata/input/claude-suggested-prompt.ansi")
	default:
		view = r.Term.MustCapture("harness/engine/testdata/input/pi-idle.ansi")
		view.Input = len(view.Rows) - 4
	}
	r.Term.Show(view)
}

// replaceRecord puts another file with the same records at the same path.
func (r *rig) replaceRecord(t *testing.T) {
	t.Helper()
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
}

// waitRead waits until the chat has read the file at the path to its end.
func (r *rig) waitRead(t *testing.T) {
	t.Helper()
	for until := time.Now().Add(30 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		end, err := r.Engine.SourceEnd(t.Context(), r.ID)
		if err == nil && end.Position > 0 && end.Read.Position == end.Position {
			return
		}
		if time.Now().After(until) {
			t.Fatal("the file was never read", end, err)
		}
	}
}

// Someone types at the desk while a turn starts under a pasted prompt.
func TestDeskTypingWhenATurnStartsUnderThePrompt(t *testing.T) {
	for _, desk := range []string{"adds", "replaces", "same words", "two lines"} {
		t.Run(desk, func(t *testing.T) {
			ctx := t.Context()
			r := newRig(t, false, nil)
			r.holdRecords(t, `"role":"assistant"`)
			text, left := "mine", "mine"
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
				typed := ""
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
					r.deskClears()
				}
				if err := r.Term.TypeKeys(ctx, r.ID, typed); err != nil {
					t.Error(err)
				}
			}
			_, _, err := r.lane.Submit(ctx, "u", "x", "now", text)
			if !seen || len(r.Term.KeysSent()) != 0 || r.Term.Line() != left {
				t.Fatalf("err=%v line=%q keys=%q", err, r.Term.Line(), r.Term.KeysSent())
			}
			if desk == "replaces" || desk == "adds" {
				// It may have been sent before what is there now came.
				if !errors.Is(err, ErrUncertain) {
					t.Fatal(err)
				}
				r.waitStatus(t, "x", "uncertain")
				return
			}
			if !errors.Is(err, errEditor) {
				t.Fatal(err)
			}
			r.wantReceipt(t, "x", "withdrawn", store.WorkingTextLeft)
			if !strings.HasSuffix(r.notice(t, store.WorkingTextLeft), text) {
				t.Fatal("the notice lost the prompt")
			}
		})
	}
}

// Someone at the desk presses Enter on the text just pasted. The prompt
// has gone, though not by this helper's key.
func TestDeskEntersThePastedPrompt(t *testing.T) {
	for _, mode := range []string{"now", "queue", "drained", "record late"} {
		t.Run(mode, func(t *testing.T) {
			ctx := t.Context()
			r := newRig(t, false, nil)
			release := r.holdRecords(t, `"role":"assistant"`)
			write := r.Term.OnSubmit
			if mode == "record late" {
				r.Term.OnSubmit = nil
			}
			pressed := false
			r.bind.check = func() {
				if pressed || r.Term.Line() != "mine" {
					return
				}
				pressed = true
				if err := r.Term.Keys(ctx, r.ID, "Enter"); err != nil {
					t.Error(err)
				}
				if mode == "record late" {
					r.bind.b.Pending = 1
				} else {
					r.waitWorking(t)
				}
			}
			var err error
			switch mode {
			case "drained":
				r.bind.b.ActiveRun = "busy"
				if _, _, err := r.lane.Submit(ctx, "u", "x", "queue", "mine"); err != nil {
					t.Fatal(err)
				}
				r.bind.b.ActiveRun = ""
				err = r.lane.Step(ctx)
			case "record late":
				_, err = r.Engine.Send(ctx, harness.SendRequest{Session: r.ID, Mode: "now", Text: "mine"})
				var told *harness.FallbackError
				if !errors.Is(err, ErrUncertain) || !errors.As(err, &told) || told.Detail != uncertainText {
					t.Fatal(err)
				}
				// In doubt, a retry must not go: it would be a second copy.
				r.bind.b.Pending = 0
				if _, err := r.Engine.Send(ctx, harness.SendRequest{Session: r.ID, Mode: "now", Text: "mine"}); !errors.Is(err, ErrUncertain) {
					t.Fatal(err)
				}
				write("mine")
				release[0]()
				for until := time.Now().Add(15 * time.Second); r.lane.held(ctx); time.Sleep(20 * time.Millisecond) {
					if time.Now().After(until) {
						t.Fatal("the record never settled it")
					}
				}
				err = nil
			default:
				_, _, err = r.lane.Submit(ctx, "u", "x", mode, "mine")
			}
			if !pressed || err != nil {
				t.Fatal(pressed, err)
			}
			if mode != "record late" {
				r.wantReceipt(t, "x", "applied", "")
			}
			for _, it := range r.Read().Items {
				if it.Notice != nil && strings.Contains(it.Notice.Text, "Not sent") {
					t.Fatal("a prompt that went was called not sent")
				}
			}
			_ = r.lane.Step(ctx)
			if !slices.Equal(r.Term.Submitted(), []string{"mine"}) || r.enters() != 1 || len(r.Term.Pasted()) != 1 {
				t.Fatal(r.Term.Log())
			}
		})
	}
}

// The first prompt makes the file, so there was none to name when it was
// claimed. A file put in its place later is still not that one.
func TestReplacedFirstRecordEndsTheWait(t *testing.T) {
	for _, agent := range []string{"pi", "claude"} {
		t.Run(agent, func(t *testing.T) {
			ctx := t.Context()
			var r *rig
			if agent == "pi" {
				r = newRig(t, true, nil)
			} else {
				r = claudeRig(t, true)
			}
			if _, _, err := r.lane.Submit(ctx, "u", "one", "now", "first"); err != nil {
				t.Fatal(err)
			}
			r.waitStatus(t, "one", "applied")
			r.waitRead(t)
			r.replaceRecord(t)
			r.waitRead(t)
			_, _, err := r.lane.Submit(ctx, "u", "two", "queue", "second")
			if !errors.Is(err, errNotRead) || !slices.Equal(r.Term.Pasted(), []string{"first"}) {
				t.Fatal(err, r.Term.Pasted())
			}
			r.wantReceipt(t, "two", "withdrawn", store.RecordReplaced)
		})
	}
}

// A prompt sent before the change was found was meant for what was there.
func TestPromptSentBeforeTheChangeWasFoundDoesNotGo(t *testing.T) {
	for _, when := range []string{"accepted meanwhile", "after the wait ran out"} {
		t.Run(when, func(t *testing.T) {
			ctx := t.Context()
			c := new(cut)
			r := newRig(t, false, c.wrap)
			r.holdRecords(t, `"first"`)
			if when == "after the wait ran out" {
				r.lane.patience = time.Nanosecond
			}
			queueTwo(t, r)
			r.wantHeld(t)
			var err error
			if when == "accepted meanwhile" {
				r.replaceRecord(t)
				c.accepted = func() {
					c.accepted = nil
					if err := r.lane.Step(ctx); !errors.Is(err, errNotRead) {
						t.Error(err)
					}
				}
				_, _, err = r.lane.Submit(ctx, "u", "three", "queue", "third")
			} else {
				if err := r.lane.Step(ctx); !errors.Is(err, errNotRead) {
					t.Fatal(err)
				}
				r.wantReceipt(t, "two", "withdrawn", store.TurnUnread)
				r.bind.b.ActiveRun = "busy"
				if _, _, err := r.lane.Submit(ctx, "u", "three", "queue", "third"); err != nil {
					t.Fatal(err)
				}
				r.replaceRecord(t)
				r.bind.b.ActiveRun = ""
				err = r.lane.Step(ctx)
			}
			if !errors.Is(err, errNotRead) || !slices.Equal(r.Term.Pasted(), []string{"first"}) {
				t.Fatal(err, r.Term.Pasted())
			}
			r.wantReceipt(t, "three", "withdrawn", store.RecordReplaced)
		})
	}
}

type admitting struct{}

// slowAdmission runs a function in the look a command is admitted on.
type slowAdmission struct {
	*testRoster
	during func()
}

func (f *slowAdmission) Bind(ctx context.Context, id string) (Binding, error) {
	if ctx.Value(admitting{}) != nil {
		f.during()
	}
	return f.testRoster.Bind(ctx, id)
}

func TestWorkspaceSendKeepsTheTimeItCameIn(t *testing.T) {
	ctx := t.Context()
	r := newRig(t, false, nil)
	r.lane.Handback()
	r.holdRecords(t, `"first"`)
	f := &slowAdmission{testRoster: &testRoster{}}
	f.set(r.bind.b)
	s := Start(ctx, r.db, r.Engine, f, f)
	defer s.Close()
	waitForLane(t, s, "chat")
	send := func(ctx context.Context, id string) {
		t.Helper()
		in := store.Send{ConversationID: "chat", Generation: "g", Mode: "queue", Content: &store.Content{Text: id}}
		if got, err := s.Command(ctx, "owner", id, in); err != nil || got.State != "accepted" {
			t.Fatal(got, err)
		}
	}
	send(ctx, "first")
	r.waitStatus(t, "first", "applied")
	send(ctx, "second")
	r.replaceRecord(t)
	f.during = func() { r.waitStatus(t, "second", "withdrawn") }
	send(context.WithValue(ctx, admitting{}, true), "third")
	r.waitStatus(t, "third", "withdrawn")
	r.wantReceipt(t, "third", "withdrawn", store.RecordReplaced)
	if !slices.Equal(r.Term.Pasted(), []string{"first"}) {
		t.Fatal(r.Term.Pasted())
	}
}

// The notice is the only copy of a refused prompt a chat shows.
func TestRefusedPromptComesBackWhole(t *testing.T) {
	ctx := t.Context()
	r := newRig(t, false, nil)
	const end, secret = "the-very-end", "ghp_0123456789abcdefghijABCDEFGHIJ012345"
	long := secret + " " + strings.Repeat("words ", 330) + end
	r.holdRecords(t, `"first"`)
	r.lane.patience = time.Nanosecond
	r.bind.b.ActiveRun = "busy"
	for _, text := range []string{"first", long} {
		if _, _, err := r.lane.Submit(ctx, "u", text[:5], "queue", text); err != nil {
			t.Fatal(err)
		}
	}
	r.bind.b.ActiveRun = ""
	if err := r.lane.Step(ctx); err != nil {
		t.Fatal(err)
	}
	r.wantHeld(t)
	if err := r.lane.Step(ctx); !errors.Is(err, errNotRead) {
		t.Fatal(err)
	}
	got := r.notice(t, store.TurnUnread)
	if !strings.HasSuffix(got, strings.Repeat("words ", 330)+end) || strings.Contains(got, secret) {
		t.Fatalf("%d characters came back", len(got))
	}
	// Past the limit it is cut after redaction, and the cut does not send
	// the person to a terminal that never had the text.
	const reason = "Too long."
	pad := strings.Repeat("x", harness.MaxItemText-len(reason)-20)
	r.lane.target.NotSent(reason, pad+" "+secret+" "+strings.Repeat("y", 100))
	got = r.notice(t, reason)
	if len(got) > harness.MaxItemText || !strings.HasSuffix(got, "…") || strings.Contains(got, "terminal") || strings.Contains(got, secret[:12]) {
		t.Fatalf("%d bytes, end %q", len(got), got[len(got)-60:])
	}
}
