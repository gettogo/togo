package terminal

import (
	"github.com/gettogo/togo/helper/internal/harness/engine"
	"testing"
	"time"
)

// The fence a restore set holds after a second helper restart: what the
// store holds of start 1 is fenced by the start stored with it.
func TestASecondHelperRestartKeepsTheStoredFence(t *testing.T) {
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

	r.session("s1", "codex", "/w", 9)
	b := Incarnation{PID: 9, Started: t0.Add(time.Hour), Birth: "boot:9"}
	id, g := ConversationID(host, "s1", "n"), generation("s1", b)
	l.set(true, engine.Waiting{Session: "s1", Conversation: "n", Named: true})
	r.setInc("s1", b)
	r.term.SessionChanged(r.started("s1", 2))
	underGeneration(t, r, id, g)
	r.flush()
	r.close()
	r = newRig(t, dir, Options{Waiting: l.waiting, SourceEnd: atEnd, Tick: 30 * time.Millisecond})
	defer r.close()
	r.session("s1", "codex", "/w", 9)
	r.setInc("s1", b)
	r.term.SessionChanged(r.started("s1", 2))
	underGeneration(t, r, id, g)
	replayPast(t, r, items, id, g, run.ID, req.ID)
}

// A restored chat named only after a helper restart still fences what
// start 1 left in the store.
func TestNamingAfterAHelperRestartKeepsTheStoredFence(t *testing.T) {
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
	r.term.Published(engine.Published{Session: "s1", Adapter: "codex", Conversation: "n", Named: true, Mapped: true, Restoring: true, Items: items})
	underGeneration(t, r, id, g)
	replayPast(t, r, items, id, g, run.ID, req.ID)
}
