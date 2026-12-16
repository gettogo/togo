package dispatch

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/sessiongen"
	"github.com/gettogo/togo/helper/internal/session"
	"github.com/gettogo/togo/helper/internal/wire/workspace"
	"github.com/gettogo/togo/helper/internal/workspace/store"
	"github.com/gettogo/togo/helper/internal/workspace/terminal"
)

// Run the real watcher, including Describe, source sampling, publication
// lag and the SQLite projection, alongside each agent's feed.
func TestPiThroughTerminalBinding(t *testing.T) {
	throughTerminalBinding(t, newRig(t, false, nil))
}

func TestClaudeThroughTerminalBinding(t *testing.T) {
	throughTerminalBinding(t, claudeRig(t, false))
}

func throughTerminalBinding(t *testing.T, r *rig) {
	t.Helper()
	ctx := t.Context()
	r.lane.Handback()
	inc := r.bind.b.Incarnation
	watcher := terminal.New(terminal.Options{
		Incarnation: func(context.Context, string) (terminal.Incarnation, error) {
			return terminal.Incarnation{PID: inc.PID, Started: inc.Started}, nil
		},
		Resolve: func(context.Context, string) (session.Session, error) {
			return session.Session{ID: r.ID, Name: "test", Managed: true, Agent: r.bind.b.Agent, Status: "running"}, nil
		},
		Describe:  r.Engine.Describe,
		SourceEnd: func(ctx context.Context, id string) error { _, err := r.Engine.SourceEnd(ctx, id); return err },
		Logf:      t.Logf,
	})
	watcher.Attach(r.db)
	defer watcher.Close()
	r.Engine.SetObserver(watcher)
	defer r.Engine.SetObserver(nil)
	if err := r.log.Append(sessiongen.Turn{Prompt: "at the desk", Say: 25}); err != nil {
		t.Fatal(err)
	}
	id := terminal.ConversationID(r.db.HostID(), r.ID, r.bind.b.Native)
	for deadline := time.Now().Add(8 * time.Second); ; time.Sleep(25 * time.Millisecond) {
		if err := watcher.Flush(ctx); err != nil {
			t.Fatal(err)
		}
		b, err := watcher.Bind(ctx, id)
		if err == nil && b.Complete && b.ActiveRun == "" && b.Actions["send"].Available {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("no ready binding: %v, %q, pending %d, send %q", err, b.Reason, b.Pending, b.Actions["send"].Reason)
		}
	}
	binder := TerminalBinder{QueueTokens: r.bind, Terminal: watcher}
	lane, err := Attach(ctx, true, r.Engine, r.db, binder, id)
	if err != nil {
		t.Fatal(err)
	}
	defer lane.Handback()
	write := r.Term.OnSubmit
	r.Term.OnSubmit = nil
	first, _, err := lane.Submit(ctx, "person", "one", "now", "one")
	if err != nil || first.Reason != store.AwaitingAgent {
		t.Fatal(first.State, first.Reason, err)
	}
	write("one")
	r.waitStatus(t, "one", "applied")
	if err := watcher.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	r.Term.OnSubmit = write
	for deadline := time.Now().Add(8 * time.Second); ; time.Sleep(25 * time.Millisecond) {
		b, err := binder.Bind(ctx, id)
		if err == nil && b.usable() && b.idle() {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("binding did not catch up", err)
		}
	}
	_, err = r.Engine.Send(ctx, harness.SendRequest{Session: r.ID, Mode: "queue", Text: "two"})
	if err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(6 * time.Second); len(r.Term.Submitted()) < 2 && time.Now().Before(deadline); time.Sleep(25 * time.Millisecond) {
		if err := lane.Step(ctx); err != nil && !errors.Is(err, harness.ErrBusy) {
			t.Fatal(err)
		}
	}
	for deadline := time.Now().Add(6 * time.Second); ; time.Sleep(25 * time.Millisecond) {
		pending, err := r.db.PendingPrompts(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if len(pending) == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("still waiting for proof", pending[0].Reason)
		}
	}
	if !slices.Equal(r.Term.Submitted(), []string{"one", "two"}) {
		t.Fatal(r.Term.Submitted())
	}
	r.Settle(2 * time.Second)
	if err := watcher.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	page, err := r.db.History(ctx, store.HistoryRequest{ConversationID: id, Direction: "after"})
	if err != nil {
		t.Fatal(err)
	}
	var prompts []string
	for _, record := range page.Items {
		m, ok := record.(*workspace.Message)
		if !ok {
			t.Fatal("history did not return messages")
		}
		if m.Author != "user" {
			continue
		}
		if m.Item != nil && m.Item.User != nil {
			prompts = append(prompts, m.Item.User.Text)
		} else if m.Body != nil {
			prompts = append(prompts, *m.Body)
		}
	}
	if !slices.Equal(prompts, []string{"at the desk", "one", "two"}) {
		t.Fatal("workspace prompts", prompts)
	}
}
