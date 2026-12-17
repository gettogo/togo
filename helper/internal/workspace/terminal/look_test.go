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
	if u := st.runs[run]; u == nil || u.EndedAt == nil {
		t.Fatalf("run %s goes on: %+v", run, u)
	}
	// A snapshot holds open requests only: the record of this one is read.
	ev, err := r.st.Follow(t.Context(), store.FollowRequest{After: r.st.Epoch() + ".0"})
	if err != nil || ev == nil {
		t.Fatalf("the record cannot be read: %v", err)
	}
	state := ""
	for _, it := range decode(t, ev.Put) {
		if q, ok := it.(*workspace.Request); ok && q.ID == req {
			state = q.State
		}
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

// The helper restarts while a turn waits on a question, and its first
// look for the process fails. The process found next is the one the
// store names: the turn and question go on with their ids. One found in
// its place is another process, and they end.
func TestARestartWhoseFirstLookFailsKeepsTheTurn(t *testing.T) {
	for name, replaced := range map[string]bool{"same process": false, "replaced": true} {
		t.Run(name, func(t *testing.T) { restartWithFailedLook(t, replaced) })
	}
}

func restartWithFailedLook(t *testing.T, replaced bool) {
	dir := t.TempDir()
	l, items := liveTurn()
	r := newRig(t, dir, Options{Waiting: l.waiting, SourceEnd: atEnd})
	r.session("s1", "codex", "/w", 4)
	a := Incarnation{PID: 4, Started: t0.Add(4 * time.Second)}
	publishCodex(r, "s1", "n", 0, items...)
	_, run, req := liveIn(t, r)
	r.close()

	r = newRig(t, dir, Options{Waiting: l.waiting, SourceEnd: atEnd})
	defer r.close()
	r.session("s1", "codex", "/w", 4)
	r.noProcess("s1", 4)
	publishCodex(r, "s1", "n", 0, items...)
	found := a
	if replaced {
		found = Incarnation{PID: 9, Started: t0.Add(9 * time.Second)}
		quiet(l)
	}
	r.setInc("s1", found)
	publishCodex(r, "s1", "n", 0)
	if replaced {
		ended(t, r, run.ID, req.ID, generation("s1", found))
	} else if c, again, q := liveIn(t, r); c.Generation != generation("s1", a) || again.ID != run.ID || q.ID != req.ID {
		t.Fatalf("after the restart: conversation in %s, run %s, request %s; want %s, %s in %s",
			c.Generation, again.ID, q.ID, run.ID, req.ID, generation("s1", a))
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

// The agent is started again in its pane and the look for the new one
// fails: nothing is acted on for the old process meanwhile, and the new
// one, found by the next looks, is a new generation.
func TestARelaunchWhoseLookFailsActsOnNothing(t *testing.T) {
	l, items := liveTurn()
	r := newRig(t, t.TempDir(), Options{Waiting: l.waiting, SourceEnd: atEnd})
	defer r.close()
	r.session("s1", "codex", "/w", 4)
	publishCodex(r, "s1", "n", 0, items...)
	_, run, req := liveIn(t, r)
	id := ConversationID(host, "s1", "n")

	r.noProcess("s1", 0)
	r.term.AgentRelaunched("s1")
	r.flush()
	if b, err := r.term.Bind(context.Background(), id); err != nil || b.Complete {
		t.Fatalf("acting on the process before the relaunch: %+v %v", b, err)
	}
	quiet(l)
	b := Incarnation{PID: 5, Started: t0.Add(5 * time.Second), Birth: "boot:5"}
	r.setInc("s1", b)
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		r.flush()
		if c := read(t, r.st).convs[id]; c != nil && c.Generation == generation("s1", b) {
			ended(t, r, run.ID, req.ID, generation("s1", b))
			return
		}
	}
	t.Fatal("the new process was never found")
}
