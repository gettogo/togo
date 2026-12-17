package terminal

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/engine"
	"github.com/gettogo/togo/helper/internal/workspace/store"
)

// After a restart of the helper alone, start 2's own running turn and open
// question stay its own: only what lower starts left is fenced.
func TestAHelperRestartKeepsTheStartsOwnQuestion(t *testing.T) {
	l, items := liveTurn()
	dir := t.TempDir()
	r := newRig(t, dir, Options{Waiting: l.waiting, SourceEnd: atEnd, Tick: 30 * time.Millisecond})
	r.session("s1", "codex", "/w", 4)
	r.term.SessionChanged(r.started("s1", 1))
	publishCodex(r, "s1", "n", 0, items...)
	liveIn(t, r)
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
	q := question("newQ", "newTurn")
	turn := runningTurn("newTurn", t0.Add(2*time.Hour))
	l.set(true, engine.Waiting{Session: "s1", Conversation: "n", Named: true, Requests: []engine.WaitingRequest{{ID: "newQ", Item: q}}})
	publishCodex(r, "s1", "n", 0, turn, q)
	r.flush()
	_, _, req := liveIn(t, r)
	r.close()

	r = newRig(t, dir, Options{Waiting: l.waiting, SourceEnd: atEnd, Tick: 30 * time.Millisecond})
	defer r.close()
	r.session("s1", "codex", "/w", 9)
	r.setInc("s1", b)
	r.term.SessionChanged(r.started("s1", 2))
	underGeneration(t, r, id, g)
	publishCodex(r, "s1", "n", 0, turn, q)
	r.flush()
	if open := openIn(read(t, r.st)); len(open) != 1 || open[0] != req.ID {
		t.Fatalf("after a helper restart start 2's own question is not open: %v", open)
	}
}

// The first turn of start 1 published before the hub's first event of it
// is kept: the end of a start 0 that never was takes nothing with it.
func TestTheFirstTurnBeforeTheSessionEventIsKept(t *testing.T) {
	r := newRig(t, t.TempDir(), Options{SourceEnd: atEnd})
	defer r.close()
	r.session("s1", "codex", "/w", 4)
	r.term.opt.Starts.Begin("s1", 1)
	r.term.opt.Starts.Confirm("s1", 1)
	info := r.started("s1", 1)
	publishCodex(r, "s1", "n", 0, runningTurn("early", t0))
	r.flush()
	r.term.SessionChanged(info)
	r.flush()
	if len(read(t, r.st).runs) == 0 {
		t.Error("the first turn of start 1 was lost")
	}
}

// A batch of start 1 that arrives after start 2 took over, from an engine
// session paused on its way, does not move the chat back.
func TestALateBatchOfAnEarlierStartIsDropped(t *testing.T) {
	r := newRig(t, t.TempDir(), Options{SourceEnd: atEnd})
	defer r.close()
	r.session("s1", "codex", "/w", 4)
	r.term.SessionChanged(r.started("s1", 1))
	publishCodex(r, "s1", "old", 0)
	r.term.opt.Starts.Begin("s1", 2)
	r.session("s1", "codex", "/w", 9)
	r.term.SessionChanged(r.started("s1", 2))
	publishCodex(r, "s1", "new", 0)
	before := r.shown("s1")
	if before != ConversationID(host, "s1", "new") {
		t.Fatal("setup")
	}
	r.term.Published(engine.Published{Session: "s1", Run: 1, Adapter: "codex", Conversation: "old", Named: true,
		Mapped: true, Items: []harness.Item{runningTurn("unseen", t0)}})
	r.flush()
	if got := r.shown("s1"); got != before {
		t.Error("a late batch of start 1 moved the chat back")
	}
}

type firstReadFails struct {
	*store.Store
	tries atomic.Int32
}

func (s *firstReadFails) FenceOf(ctx context.Context, conversation, session string, start int) ([]store.Fenced, []store.Fenced, error) {
	if s.tries.Add(1) == 1 {
		return nil, nil, errors.New("transient")
	}
	return s.Store.FenceOf(ctx, conversation, session, start)
}

// A fence that could not be read is read again, and nothing of the
// conversation is written as live meanwhile.
func TestAFenceThatCouldNotBeReadIsReadAgain(t *testing.T) {
	l, items := liveTurn()
	dir := t.TempDir()
	opt := Options{Waiting: l.waiting, SourceEnd: atEnd, Tick: 30 * time.Millisecond, Retry: 10 * time.Millisecond}
	r := newRig(t, dir, opt)
	r.session("s1", "codex", "/w", 4)
	r.term.SessionChanged(r.started("s1", 1))
	publishCodex(r, "s1", "n", 0, items...)
	liveIn(t, r)
	quiet(l)
	r.term.SessionRemoved("s1", 1)
	r.flush()
	r.close()

	r = newRig(t, dir, opt)
	defer r.close()
	broken := &firstReadFails{Store: r.st}
	r.term.Attach(broken)
	r.session("s1", "codex", "/w", 9)
	l.set(true, engine.Waiting{Session: "s1", Conversation: "n", Named: true})
	r.term.SessionChanged(r.started("s1", 2))
	publishCodex(r, "s1", "n", 0, items[:1]...)
	time.Sleep(240 * time.Millisecond)
	r.flush()
	if broken.tries.Load() < 2 {
		t.Errorf("the fence was read %d times, want it read again", broken.tries.Load())
	}
	for _, u := range read(t, r.st).runs {
		if u.EndedAt == nil {
			t.Errorf("start 1's run is live after a read that failed once: %+v", u)
		}
	}
}
