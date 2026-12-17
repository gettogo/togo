package terminal

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/engine"
)

// newTurn is what agent B does in the same chat before a look finds it:
// turn-2 runs, and then asks question q2.
func newTurn(r *rig, l *live) {
	turn := harness.Item{ID: "turn-2", TurnID: "turn-2", Kind: harness.KindTurn, At: t0.Add(time.Minute),
		Turn: &harness.TurnBody{State: harness.StateRunning, Started: t0.Add(time.Minute)}}
	publishCodex(r, "s1", "n", 0, turn)
	q := question("q2", "turn-2")
	l.set(true, engine.Waiting{Session: "s1", Conversation: "n", Named: true, Requests: []engine.WaitingRequest{{ID: "q2", Item: q}}})
	publishCodex(r, "s1", "n", 0, q)
}

// bFound checks, once B is found, that A's run and question ended, and
// that B's turn and question go on under B's generation and can be
// acted on; before, nothing of B could be.
func bFound(t *testing.T, r *rig, b Incarnation, run, req string) {
	t.Helper()
	id := ConversationID(host, "s1", "n")
	if bd, err := r.term.Bind(context.Background(), id); err != nil || bd.Complete {
		t.Fatalf("acting before the process is known: %+v %v", bd, err)
	}
	for _, o := range openIn(read(t, r.st)) {
		if o != req {
			t.Fatalf("B's question %s is in the record before B is known", o)
		}
	}
	r.setInc("s1", b)
	g := generation("s1", b)
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		r.flush()
		if c := read(t, r.st).convs[id]; c != nil && c.Generation == g {
			break
		}
	}
	ended(t, r, run, req, g)
	c, now, q := liveIn(t, r)
	if now.Generation != g || q.Generation != g || c.ActiveRunID != now.ID {
		t.Fatalf("B's run %+v and question %+v, want both in %s", now, q, g)
	}
	bd, err := r.term.Bind(context.Background(), id)
	if err != nil || !bd.Complete || bd.ActiveRun != "turn-2" || !slices.Equal(bd.OpenRequests, []string{"q2"}) {
		t.Fatalf("binding %+v %v; want B's turn-2 and q2", bd, err)
	}
}

// The agent is started again in its pane and the look for the new one
// fails. Nothing is acted on meanwhile; B's own turn and question, begun
// before a look finds it, are B's, and A's end.
func TestARelaunchWhoseLookFailsActsOnNothing(t *testing.T) {
	l, items := liveTurn()
	r := newRig(t, t.TempDir(), Options{Waiting: l.waiting, SourceEnd: atEnd})
	defer r.close()
	r.session("s1", "codex", "/w", 4)
	publishCodex(r, "s1", "n", 0, items...)
	_, run, req := liveIn(t, r)

	r.noProcess("s1", 0)
	r.term.AgentRelaunched("s1")
	r.flush()
	quiet(l)
	newTurn(r, l)
	bFound(t, r, Incarnation{PID: 5, Started: t0.Add(5 * time.Second), Birth: "boot:5"}, run.ID, req.ID)
}

// The same with a helper restart instead of the relaunch event: the
// person resumed the chat at the desk while no helper ran.
func TestARestartAfterARelaunchAtTheDesk(t *testing.T) {
	dir := t.TempDir()
	l, items := liveTurn()
	r := newRig(t, dir, Options{Waiting: l.waiting, SourceEnd: atEnd})
	r.session("s1", "codex", "/w", 4)
	publishCodex(r, "s1", "n", 0, items...)
	_, run, req := liveIn(t, r)
	r.close()

	quiet(l)
	r = newRig(t, dir, Options{Waiting: l.waiting, SourceEnd: atEnd})
	defer r.close()
	r.session("s1", "codex", "/w", 4)
	r.noProcess("s1", 0)
	newTurn(r, l)
	bFound(t, r, Incarnation{PID: 5, Started: t0.Add(5 * time.Second), Birth: "boot:5"}, run.ID, req.ID)
}
