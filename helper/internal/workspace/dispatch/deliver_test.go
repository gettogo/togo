package dispatch

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/e2e/support"
	"github.com/gettogo/togo/helper/internal/harness/enginetest"
	"github.com/gettogo/togo/helper/internal/harness/procs"
	"github.com/gettogo/togo/helper/internal/harness/sessiongen"
	"github.com/gettogo/togo/helper/internal/workspace/store"
	"github.com/gettogo/togo/helper/internal/workspace/terminal"
)

type binding struct {
	testQueueTokens
	b     Binding
	check func()
}

func (b *binding) Bind(context.Context, string) (Binding, error) {
	if b.check != nil {
		b.check()
	}
	return b.b, nil
}

type rig struct {
	*enginetest.Rig
	lane *Lane
	db   *store.Store
	bind *binding
	opts store.Options
	log  *sessiongen.Layout
}

func newRig(t *testing.T, first bool, wrap func(Ledger) Ledger) *rig {
	t.Helper()
	env := support.NewEnv(t, 10*time.Minute)
	pids := support.ProcsOf(t)
	b := Binding{Binding: terminal.Binding{ConversationID: "chat", Generation: "g", Agent: "pi", Availability: "online", Complete: true, Actions: map[string]terminal.Action{"send": {Available: true}, "queue": {Available: true}}}}
	b.Incarnation.PID = pids()[0]
	started, err := procs.Started(b.Incarnation.PID)
	if err != nil {
		t.Fatal(err)
	}
	b.Incarnation.Started = started
	script := sessiongen.Script{Seed: 31, Start: env.Start, Cwd: env.Cwd}
	if !first {
		script.Turns = []sessiongen.Turn{{Say: 20}}
	}
	log, err := sessiongen.Write(env.Home, &sessiongen.Pi{}, script)
	if err != nil {
		t.Fatal(err)
	}
	path := log.Mains[0]
	head, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	// The generator omits version, which the ordinary mapper ignores.
	head = bytes.Replace(head, []byte(`"type":"session"`), []byte(`"type":"session","version":3`), 1)
	if first {
		b.LaunchFile = path
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	} else if err := os.WriteFile(path, head, 0600); err != nil {
		t.Fatal(err)
	}
	r := env.RigMod(t, "pi", func(o *enginetest.Options) { o.PanePIDs = pids })
	b.SessionID = r.ID
	if !first {
		support.SettleUntil(r, 1)
		m, err := r.Engine.SourceEnd(t.Context(), r.ID)
		if err != nil {
			t.Fatal(err)
		}
		b.Native = m.Conversation
	} else {
		r.Settle(time.Second)
	}
	view := r.Term.MustCapture("harness/engine/testdata/input/pi-idle.ansi")
	view.Input = len(view.Rows) - 4
	r.Term.Show(view)
	support.Now(log)
	r.Term.OnSubmit = func(text string) {
		if first {
			if err := os.WriteFile(path, head, 0600); err != nil {
				t.Error(err)
			}
			// Append dates the file by the last generated record. Backdating
			// it on macOS can also move its birth before the send's anchor.
			support.Now(log)
			first = false
		}
		if err := log.Append(sessiongen.Turn{Prompt: text, Say: 30}); err != nil {
			t.Error(err)
		}
	}
	return attachRig(t, r, b, log, wrap)
}

func attachRig(t *testing.T, r *enginetest.Rig, b Binding, log *sessiongen.Layout, wrap func(Ledger) Ledger) *rig {
	t.Helper()
	ctx := t.Context()
	opts := store.Options{Dir: t.TempDir(), HostID: "h", Now: time.Now, NewID: rand.Text}
	db, err := store.Open(ctx, opts)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := db.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	if err := db.RecordReading(ctx, store.Reading{ConversationID: "chat", Conversation: &store.ConversationUpdate{ProjectID: "p", Title: "Test", Agent: b.Agent, Route: "terminal", Generation: "g", Availability: "online", Actions: map[string]store.Offer{"send": {Available: true}, "queue": {Available: true}}}}); err != nil {
		t.Fatal(err)
	}
	var ledger Ledger = db
	if wrap != nil {
		ledger = wrap(db)
	}
	binder := &binding{b: b}
	lane, err := Attach(ctx, true, r.Engine, ledger, binder, "chat")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(lane.Handback)
	x := &rig{r, lane, db, binder, opts, log}
	t.Cleanup(func() { x.db.Close() })
	return x
}

func TestPiOnce(t *testing.T) {
	for _, name := range []string{"named", "first"} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t, name == "first", nil)
			if name == "first" {
				// Model a pause between opening the terminal and the first
				// real Enter, longer than a generated turn. No wall-clock sleep.
				r.log.Skip(-time.Minute)
			}
			for range 2 {
				receipt, _, err := r.lane.Submit(t.Context(), "person", "one", "now", "hello")
				if err != nil || receipt.State != "applied" {
					t.Fatalf("state=%v reason=%s err=%v keys=%d", receipt.State, receipt.Reason, err, len(r.Term.Log()))
				}
			}
			if got := r.Term.Submitted(); !slices.Equal(got, []string{"hello"}) {
				t.Fatal(got)
			}
		})
	}
}

func TestPiQueueStop(t *testing.T) {
	r := newRig(t, false, nil)
	r.bind.b.ActiveRun = "busy"
	ctx := t.Context()
	if _, _, err := r.lane.Submit(ctx, "person", "a", "now", "busy"); !errors.Is(err, harness.ErrBusy) {
		t.Fatal(err)
	}
	send := func(text string) string {
		res, err := r.Engine.Send(ctx, harness.SendRequest{Session: r.ID, Text: text, Mode: "queue"})
		if err != nil || res.Item.User == nil || !res.Item.User.Queued {
			t.Fatal(err)
		}
		return res.Item.ID
	}
	id := send("cancel")
	send("keep")
	result, err := r.Engine.Act(ctx, harness.ActionRequest{Session: r.ID, Action: harness.ActionStop, Target: id})
	if err != nil || result.Result != harness.ResultApplied {
		t.Fatal(result, err)
	}
	r.bind.b.ActiveRun = ""
	if err := r.lane.Step(ctx); err != nil {
		t.Fatal(err)
	}
	if got := r.Term.Submitted(); !slices.Equal(got, []string{"keep"}) {
		t.Fatal(got)
	}
}

func TestIdleAgentMustDrawItsEditorBeforeOfferingSend(t *testing.T) {
	for _, agent := range []string{"pi", "opencode"} {
		t.Run(agent, func(t *testing.T) {
			var r *rig
			var editor enginetest.Screen
			if agent == "pi" {
				r = newRig(t, false, nil)
				editor = r.Term.MustCapture("harness/engine/testdata/input/pi-idle.ansi")
				editor.Input = len(editor.Rows) - 4
			} else {
				r = openCodeRig(t, new(cut))
				editor = openCodeScreen()
			}
			r.lane.Handback()
			r.Term.Show(enginetest.Screen{Rows: []string{"Starting..."}})
			lane, err := Attach(t.Context(), true, r.Engine, r.db, r.bind, "chat")
			if err != nil {
				t.Fatal(err)
			}
			defer lane.Handback()
			if lane.atAttach != noEditor {
				t.Fatal("ready before the editor appeared")
			}
			r.Term.Show(editor)
			if why := lane.editorBlock(t.Context()); why != "" {
				t.Fatal(why)
			}
			if err := r.Term.TypeKeys(t.Context(), r.ID, "draft"); err != nil {
				t.Fatal(err)
			}
			if why := lane.editorBlock(t.Context()); why != unsentText {
				t.Fatal("missing draft warning", why)
			}
		})
	}
}
