package dispatch

import (
	"context"
	"crypto/rand"
	"errors"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/e2e/support"
	"github.com/gettogo/togo/helper/internal/harness/engine"
	"github.com/gettogo/togo/helper/internal/harness/enginetest"
	"github.com/gettogo/togo/helper/internal/session"
	"github.com/gettogo/togo/helper/internal/wire"
	"github.com/gettogo/togo/helper/internal/wire/workspace"
	"github.com/gettogo/togo/helper/internal/workspace/store"
	"github.com/gettogo/togo/helper/internal/workspace/terminal"
)

// servedRig is one agent through all of it: its records read by the real
// engine, its dialogs by the real approval store, and both by the
// workspace a desktop answers through.
type servedRig struct {
	*enginetest.Rig
	db   *store.Store
	term *terminal.Terminal
	svc  *Service
}

func newServedRig(t *testing.T, env support.Env, agent string) *servedRig {
	t.Helper()
	r := &servedRig{}
	db, err := store.Open(t.Context(), store.Options{Dir: t.TempDir(), HostID: "h", Now: time.Now, NewID: rand.Text})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Recover(t.Context()); err != nil {
		t.Fatal(err)
	}
	r.db = db
	var eng atomic.Pointer[engine.Engine]
	r.term = terminal.New(terminal.Options{
		WorkspaceAction: Serves, Tick: 30 * time.Millisecond,
		Waiting: func(s string) (engine.Waiting, bool) {
			if e := eng.Load(); e != nil {
				return e.Waiting(s)
			}
			return engine.Waiting{}, false
		},
		Describe: func(ctx context.Context, s string) (harness.Descriptor, error) {
			if e := eng.Load(); e != nil {
				return e.Describe(ctx, s)
			}
			return harness.Descriptor{}, errors.New("not served yet")
		},
		Resolve: func(_ context.Context, s string) (session.Session, error) {
			return session.Session{ID: s, Name: s, Agent: agent, Cwd: env.Cwd, Status: "running", Managed: true}, nil
		},
		Incarnation: func(context.Context, string) (terminal.Incarnation, error) { return answerProcess, nil },
		Approval: func(_, id string) (wire.Approval, bool) {
			if eng.Load() == nil {
				return wire.Approval{}, false
			}
			return r.Approvals.Waiting(id)
		},
		SourceEnd: func(ctx context.Context, s string) error { _, err := eng.Load().SourceEnd(ctx, s); return err },
	})
	r.term.Attach(db)
	t.Cleanup(func() { r.term.Close(); db.Close() })
	r.Rig = env.RigWith(t, enginetest.Options{Agent: agent, Observer: r.term, NoRedact: true})
	eng.Store(r.Engine)
	r.svc = Start(t.Context(), db, r.Engine, TerminalBinder{Terminal: r.term}, r.term)
	r.svc.SetAnswers(r.Approvals, r.Engine)
	t.Cleanup(r.svc.Close)
	t.Cleanup(func() {
		for _, a := range r.Pending() {
			r.Approvals.CloseGone(a.RequestID, "")
		}
	})
	return r
}

// open waits for the open request ok accepts, and says whether its
// conversation offers an answer.
func (r *servedRig) open(t *testing.T, ok func(q *workspace.Request, offered bool) bool) *workspace.Request {
	t.Helper()
	var last *workspace.Request
	var can, linked bool
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if err := r.term.Flush(t.Context()); err != nil {
			t.Fatal(err)
		}
		page, err := r.db.Snapshot(t.Context(), store.SnapshotRequest{Forms: true})
		if err != nil {
			t.Fatal(err)
		}
		var open []*workspace.Request
		offered := false
		for _, it := range page.Items {
			switch x := it.(type) {
			case *workspace.Request:
				if x.State == "open" {
					open = append(open, x)
				}
			case *workspace.Conversation:
				offered = offered || slices.Contains(x.Actions, "answer")
			}
		}
		for _, q := range open {
			last, can, linked = q, offered, r.linked(t, q)
			// The engine links a question to the request it offers the
			// phone a moment later, which changes it for an answer.
			if ok(q, offered) && linked {
				return q
			}
		}
	}
	t.Fatalf("no such request; the last one open was %+v, offered %v, linked %v", last, can, linked)
	return nil
}

// linked reports whether q is one of the approval store's own, or names
// the request that stands for it there now.
func (r *servedRig) linked(t *testing.T, q *workspace.Request) bool {
	t.Helper()
	open, err := r.db.OpenRequests(t.Context(), r.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, o := range open {
		if o.ID == q.ID {
			return slices.ContainsFunc(r.Pending(), func(a wire.Approval) bool { return a.RequestID == o.Linked || a.RequestID == o.Native })
		}
	}
	return false
}

func pick(q *workspace.Request, choice string) store.Answer {
	return store.Answer{ConversationID: q.ConversationID, Generation: q.Generation, RunID: q.RunID, RequestID: q.ID, RequestRev: q.Rev, ChoiceID: choice}
}

func (r *servedRig) submit(t *testing.T, id string, in store.Answer) workspace.Receipt {
	t.Helper()
	if _, err := r.svc.Command(t.Context(), "owner", id, in); err != nil {
		t.Fatal(err)
	}
	res, err := r.db.ReadReceipt(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	return res
}
