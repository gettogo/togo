package terminal

import (
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/engine"
)

// replayPast has B's feed read A's turn and question again, out of order,
// and checks they stay ended under B.
func replayPast(t *testing.T, r *rig, items []harness.Item, id, g, run, req string) {
	t.Helper()
	time.Sleep(60 * time.Millisecond) // a tick or two
	for _, it := range [][]harness.Item{items[1:], items[:1]} {
		r.term.Published(engine.Published{Session: "s1", Adapter: "codex", Conversation: "n", Named: true,
			Mapped: true, Restoring: true, Items: it})
	}
	publishCodex(r, "s1", "n", 0)
	st := underGeneration(t, r, id, g)
	for _, u := range st.runs {
		if u.ConversationID == id && u.EndedAt == nil {
			t.Errorf("A's turn brought back under B: %+v", u)
		}
	}
	if open := openIn(st); len(open) != 0 {
		t.Errorf("A's question open under B: %v", open)
	}
	ended(t, r, run, req, g)
}

// The helper restarts between start 1's removal and start 2: the worker
// that comes up knows nothing of start 1, only the store does. A's turn
// and question, read again by B's feed, stay ended.
func TestARestoreAcrossAHelperRestartFencesThePast(t *testing.T) {
	l, items := liveTurn()
	dir := t.TempDir()
	r := newRig(t, dir, Options{Waiting: l.waiting, SourceEnd: atEnd, Tick: 30 * time.Millisecond})
	r.session("s1", "codex", "/w", 4)
	r.term.SessionChanged(r.started("s1", 1))
	publishCodex(r, "s1", "n", 0, items...)
	_, run, req := liveIn(t, r)
	quiet(l)
	r.term.SessionRemoved("s1", 1)
	r.flush()
	r.close()

	r = newRig(t, dir, Options{Waiting: l.waiting, SourceEnd: atEnd, Tick: 30 * time.Millisecond})
	defer r.close()
	r.session("s1", "codex", "/w", 9)
	b := Incarnation{PID: 9, Started: t0.Add(time.Hour), Birth: "boot:9"}
	id, g := ConversationID(host, "s1", "n"), generation("s1", b)
	l.set(true, engine.Waiting{Session: "s1", Conversation: "n", Named: true})
	r.setInc("s1", b)
	r.term.SessionChanged(r.started("s1", 2))
	underGeneration(t, r, id, g)
	replayPast(t, r, items, id, g, run.ID, req.ID)
}

// Start 2's chat is shown unnamed first, and only later named as the
// conversation start 1 had. What start 1 ran and asked stays fenced.
func TestARestoreBeforeTheChatIsNamedFencesThePast(t *testing.T) {
	l, items := liveTurn()
	r := newRig(t, t.TempDir(), Options{Waiting: l.waiting, SourceEnd: atEnd, Tick: 30 * time.Millisecond})
	defer r.close()
	r.session("s1", "codex", "/w", 4)
	r.term.SessionChanged(r.started("s1", 1))
	publishCodex(r, "s1", "n", 0, items...)
	_, run, req := liveIn(t, r)
	quiet(l)
	r.term.SessionRemoved("s1", 1)
	r.flush()
	b := Incarnation{PID: 9, Started: t0.Add(time.Hour), Birth: "boot:9"}
	id, g := ConversationID(host, "s1", "n"), generation("s1", b)
	r.setInc("s1", b)
	r.term.SessionChanged(r.started("s1", 2))
	publishCodex(r, "s1", "", 0)
	l.set(true, engine.Waiting{Session: "s1", Conversation: "n", Named: true})
	publishCodex(r, "s1", "n", 0)
	underGeneration(t, r, id, g)
	replayPast(t, r, items, id, g, run.ID, req.ID)
}

// The helper restarts between the starts, and start 2's chat is shown
// unnamed before the agent names it as start 1's conversation: the store
// merges the new conversation into the recorded one, which the worker
// does not hold. What start 1 ran and asked stays fenced all the same.
func TestARestoreMergedAcrossAHelperRestartFencesThePast(t *testing.T) {
	l, items := liveTurn()
	dir := t.TempDir()
	r := newRig(t, dir, Options{Waiting: l.waiting, SourceEnd: atEnd, Tick: 30 * time.Millisecond})
	r.session("s1", "codex", "/w", 4)
	r.term.SessionChanged(r.started("s1", 1))
	publishCodex(r, "s1", "n", 0, items...)
	_, run, req := liveIn(t, r)
	quiet(l)
	r.term.SessionRemoved("s1", 1)
	r.flush()
	r.close()

	r = newRig(t, dir, Options{Waiting: l.waiting, SourceEnd: atEnd, Tick: 30 * time.Millisecond})
	defer r.close()
	r.session("s1", "codex", "/w", 9)
	b := Incarnation{PID: 9, Started: t0.Add(time.Hour), Birth: "boot:9"}
	id, g := ConversationID(host, "s1", "n"), generation("s1", b)
	r.setInc("s1", b)
	r.term.SessionChanged(r.started("s1", 2))
	publishCodex(r, "s1", "", 0)
	r.flush()
	l.set(true, engine.Waiting{Session: "s1", Conversation: "n", Named: true})
	publishCodex(r, "s1", "n", 0)
	underGeneration(t, r, id, g)
	replayPast(t, r, items, id, g, run.ID, req.ID)
}
