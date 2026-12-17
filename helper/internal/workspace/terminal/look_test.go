package terminal

import (
	"context"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness/engine"
	"github.com/gettogo/togo/helper/internal/wire/workspace"
	"github.com/gettogo/togo/helper/internal/workspace/store"
)

// noProcess makes every look for the session's process fail; pane, when
// set, is the pid such a look still sees.
func (r *rig) noProcess(id string, pane int) {
	r.mu.Lock()
	delete(r.inc, id)
	r.panes[id] = pane
	r.mu.Unlock()
}

// ended fails unless the run and request are over in the store and the
// conversation is under generation gen.
func ended(t *testing.T, r *rig, run, req, gen string) {
	t.Helper()
	st := read(t, r.st)
	c := st.convs[ConversationID(host, "s1", "n")]
	if c == nil || c.Generation != gen || c.ActiveRunID == run {
		t.Fatalf("conversation %+v, want it under %s without run %s", c, gen, run)
	}
	// A snapshot holds open requests and recent runs only: their own
	// records are read.
	ev, err := r.st.Follow(t.Context(), store.FollowRequest{After: r.st.Epoch() + ".0"})
	if err != nil || ev == nil {
		t.Fatalf("the record cannot be read: %v", err)
	}
	state, over := "", false
	for _, it := range decode(t, ev.Put) {
		switch v := it.(type) {
		case *workspace.Request:
			if v.ID == req {
				state = v.State
			}
		case *workspace.Run:
			if v.ID == run {
				over = v.EndedAt != nil
			}
		}
	}
	if !over {
		t.Fatalf("run %s goes on", run)
	}
	if state == "" || state == "open" {
		t.Fatalf("request %s is %q, want it closed", req, state)
	}
}

// atEnd is an agent record whose end can always be read, so a binding
// over a known process is complete.
func atEnd(context.Context, string) error { return nil }

// quiet is the session asking nothing any more, as after its agent left.
func quiet(l *live) {
	l.set(true, engine.Waiting{Session: "s1", Conversation: "n", Named: true})
}

// Agent A showed a question while no look succeeded, then B took the
// pane: B began after the conversation was shown, or its pid is not the
// one the failed looks saw. Either way B is another process, and A's run
// and question end.
func TestAnotherProcessFoundLateEndsTheTurn(t *testing.T) {
	for name, tc := range map[string]struct {
		pane int
		b    Incarnation
	}{
		"started after it was shown": {4, Incarnation{PID: 4, Started: time.Now().Add(time.Minute), Birth: "boot:4"}},
		"another pid than was seen":  {4, Incarnation{PID: 5, Started: t0.Add(5 * time.Second), Birth: "boot:5"}},
	} {
		t.Run(name, func(t *testing.T) {
			l, items := liveTurn()
			r := newRig(t, t.TempDir(), Options{Waiting: l.waiting, SourceEnd: atEnd})
			defer r.close()
			r.session("s1", "codex", "/w", 4)
			r.noProcess("s1", tc.pane)
			publishCodex(r, "s1", "n", 0, items...)
			_, run, req := liveIn(t, r)
			quiet(l)
			r.setInc("s1", tc.b)
			publishCodex(r, "s1", "n", 0)
			ended(t, r, run.ID, req.ID, generation("s1", tc.b))
		})
	}
}

// A process not found is looked for again soon, without waiting for the
// session to say anything: the conversation becomes one that can be
// acted on within a few seconds.
func TestAProcessNotFoundIsLookedForAgain(t *testing.T) {
	l, items := liveTurn()
	r := newRig(t, t.TempDir(), Options{Waiting: l.waiting, SourceEnd: atEnd})
	defer r.close()
	r.session("s1", "codex", "/w", 4)
	r.noProcess("s1", 0)
	publishCodex(r, "s1", "n", 0, items...)
	id := ConversationID(host, "s1", "n")
	r.setInc("s1", Incarnation{PID: 4, Started: t0.Add(4 * time.Second)})
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		if b, err := r.term.Bind(context.Background(), id); err == nil && b.Complete {
			liveIn(t, r)
			return
		}
	}
	t.Fatal("the process was never looked for again")
}
