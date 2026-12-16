package terminal

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness/coverage"
	"github.com/gettogo/togo/helper/internal/harness/e2e/support"
	"github.com/gettogo/togo/helper/internal/harness/engine"
	"github.com/gettogo/togo/helper/internal/harness/enginetest"
	"github.com/gettogo/togo/helper/internal/harness/sessiongen"
	"github.com/gettogo/togo/helper/internal/wire"
	"github.com/gettogo/togo/helper/internal/wire/workspace"
	"github.com/gettogo/togo/helper/internal/workspace/store"
)

// approvalRun is the real engine and approval store of one session,
// watched by a Terminal writing to a real workspace store.
type approvalRun struct {
	t   *testing.T
	dir string
	er  *enginetest.Rig
	w   *rig
	cur atomic.Pointer[enginetest.Rig]
	// failing makes every read of what the session waits on fail; pid is
	// the agent's process, kept across a helper restart.
	failing atomic.Bool
	// blind makes only the engine's reads fail; the approval store still
	// answers.
	blind atomic.Bool
	pid   int
	// grace is the Terminal's CloseGrace; zero keeps its default.
	grace time.Duration
	// ids are the store's ids of the requests open at the last check.
	ids map[string]string
	// term is the Terminal the rig hands its batches and events to: a
	// restart replaces it while the rig's goroutines run.
	term atomic.Pointer[Terminal]
}

// screenAgent starts a terminal agent whose approvals the helper notices
// on its screen.
func screenAgent(t *testing.T, ttl time.Duration) *approvalRun {
	t.Helper()
	ids, err := coverage.TerminalAgents()
	if err != nil || len(ids) == 0 {
		t.Fatalf("terminal agents %v: %v", ids, err)
	}
	e := support.NewEnv(t, time.Hour)
	if _, err := sessiongen.Write(e.Home, sessiongen.Terminal{}, sessiongen.Script{Seed: 1, Start: e.Start, Cwd: e.Cwd}); err != nil {
		t.Fatal(err)
	}
	a := &approvalRun{t: t, dir: t.TempDir()}
	a.watch()
	a.er = e.RigMod(t, ids[0], func(o *enginetest.Options) {
		o.Observer, o.OnEvent, o.ApprovalTTL = a, a.Observe, ttl
	})
	a.cur.Store(a.er)
	return a
}

// watch starts a Terminal over the store, as a helper process does.
func (a *approvalRun) watch() {
	a.w = newRig(a.t, a.dir, Options{CloseGrace: a.grace, Approval: func(session, id string) (wire.Approval, bool) {
		if r := a.cur.Load(); r != nil {
			for _, p := range r.Approvals.Pending(session) {
				if p.RequestID == id {
					return p, true
				}
			}
		}
		return wire.Approval{}, false
	}, Sessions: func(context.Context) ([]string, error) {
		if r := a.cur.Load(); r != nil {
			return []string{r.ID}, nil
		}
		return nil, nil
	}, Pending: func(session string) ([]wire.Approval, bool) {
		if r := a.cur.Load(); r != nil && !a.failing.Load() {
			return r.Approvals.Pending(session), true
		}
		return nil, false
	}, Waiting: func(session string) (engine.Waiting, bool) {
		if r := a.cur.Load(); r != nil && !a.failing.Load() && !a.blind.Load() {
			return r.Engine.Waiting(session)
		}
		return engine.Waiting{}, false
	}})
	a.term.Store(a.w.term)
}

// restart restarts the helper: the engine and the Terminal both stop and
// start again over the same files and store.
func (a *approvalRun) restart() {
	// As the daemon stops: the watcher first, so what stopping closes is
	// not taken for the agent's word.
	a.w.close()
	// Nothing reads the rig while it is built again.
	a.cur.Store(nil)
	a.er.Stop()
	a.watch()
	if a.pid > 0 {
		a.w.session(a.er.ID, "terminal", "/p", a.pid)
	}
	a.er.Start()
	a.cur.Store(a.er)
}

// Published and Observe hand the rig's batches and events to the current
// Terminal.
func (a *approvalRun) Published(p engine.Published) {
	if t := a.term.Load(); t != nil {
		t.Published(p)
	}
}

func (a *approvalRun) Observe(ev wire.Event) {
	if t := a.term.Load(); t != nil {
		t.Observe(ev)
	}
}

// requests is every request the store holds, closed ones too, as a
// follower from the start of the store's history reads them.
func (a *approvalRun) requests() map[string]*workspace.Request {
	a.t.Helper()
	a.w.flush()
	ev, err := a.w.st.Follow(context.Background(), store.FollowRequest{After: a.w.st.Epoch() + ".0"})
	if err != nil {
		a.t.Fatal(err)
	}
	out := map[string]*workspace.Request{}
	if ev == nil {
		return out
	}
	for _, it := range decode(a.t, ev.Put) {
		if q, ok := it.(*workspace.Request); ok {
			out[q.ID] = q
		}
	}
	return out
}

// one waits until the store holds exactly one request in state, and
// returns it.
func (a *approvalRun) one(state string) *workspace.Request {
	a.t.Helper()
	var all map[string]*workspace.Request
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		all = a.requests()
		for _, q := range all {
			if len(all) == 1 && q.State == state {
				return q
			}
		}
	}
	var got []string
	for _, q := range all {
		got = append(got, q.State+" "+q.Question)
	}
	a.t.Fatalf("requests %v, want exactly one %s", got, state)
	return nil
}

// ended waits until the one request is no longer open.
func (a *approvalRun) ended() {
	a.t.Helper()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		all := a.requests()
		for _, q := range all {
			if len(all) == 1 && q.State != "open" {
				return
			}
		}
	}
	a.t.Fatalf("requests %d, want one no longer open", len(a.requests()))
}

func (a *approvalRun) prompt() wire.Approval {
	a.t.Helper()
	a.er.Term.Open(&enginetest.Dialog{Screen: a.er.Term.MustCapture("detect/testdata/generic/yn.txt")})
	a.er.Look()
	return a.er.WaitPending(1, 3*time.Second)[0]
}

// An approval the helper notices on the agent's screen is in the record,
// open with the store's choices, and ends the way it ended.
func TestScreenApprovalInTheRecord(t *testing.T) {
	t.Run("answered by phone", func(t *testing.T) {
		a := screenAgent(t, 0)
		defer a.w.close()
		p := a.prompt()
		q := a.one("open")
		if len(q.Choices) != len(p.Options) || q.ExpiresAt == "" || !strings.Contains(q.Question, p.Title) {
			t.Fatalf("request %+v for approval %+v", q, p)
		}
		if err := a.er.Answer(p.RequestID, wire.DecisionApprove); err != nil {
			t.Fatal(err)
		}
		a.one("answered")
	})
	t.Run("answered at the desk", func(t *testing.T) {
		a := screenAgent(t, 0)
		defer a.w.close()
		a.prompt()
		a.one("open")
		a.er.Term.CloseDialog()
		a.er.Look()
		a.one("answered")
	})
	t.Run("renewed while it waits", func(t *testing.T) {
		a := screenAgent(t, time.Second)
		defer a.w.close()
		a.prompt()
		first := a.one("open").ExpiresAt
		time.Sleep(2500 * time.Millisecond)
		if again := a.one("open"); again.ExpiresAt == first {
			t.Fatalf("the renewed request still expires at %s", first)
		}
		a.er.Term.CloseDialog()
		a.er.Look()
		a.one("answered")
	})
	t.Run("agent exited", func(t *testing.T) {
		a := screenAgent(t, 0)
		defer a.w.close()
		a.prompt()
		a.one("open")
		a.er.Exit()
		// The approval store closes it as the prompt left the screen.
		a.ended()
	})
	t.Run("helper restarted while it is open", func(t *testing.T) {
		a := screenAgent(t, 0)
		defer func() { a.w.close() }()
		p := a.prompt()
		a.one("open")
		a.restart()
		a.er.Look()
		a.one("open")
		if err := a.er.Answer(p.RequestID, wire.DecisionApprove); err != nil {
			t.Fatal(err)
		}
		a.one("answered")
	})
}

// A hook that asks and waits for an answer (local.ask) is in the record,
// answered by phone or expired.
func TestHookApprovalInTheRecord(t *testing.T) {
	ask := func(a *approvalRun, timeout int) <-chan error {
		done := make(chan error, 1)
		id := a.er.ID
		go func() {
			_, err := a.er.Call(wire.MethodLocalAsk, wire.AskParams{SessionID: &id, Title: "Allow Bash: make test",
				Options: []string{"Yes", "No"}, TimeoutSec: timeout})
			done <- err
		}()
		return done
	}
	t.Run("answered by phone", func(t *testing.T) {
		a := screenAgent(t, 0)
		defer a.w.close()
		done := ask(a, 60)
		p := a.er.WaitPending(1, 3*time.Second)[0]
		if q := a.one("open"); len(q.Choices) != 2 {
			t.Fatalf("request %+v", q)
		}
		if err := a.er.Answer(p.RequestID, wire.DecisionApprove); err != nil {
			t.Fatal(err)
		}
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		a.one("answered")
	})
	t.Run("expired", func(t *testing.T) {
		a := screenAgent(t, time.Second)
		defer a.w.close()
		// It may open and expire before anyone looks: it is in the record
		// all the same, once, ended as it ended.
		done := ask(a, 1)
		<-done
		a.one("expired")
	})
}
