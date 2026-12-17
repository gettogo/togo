package terminal

import (
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/engine"
)

// Start 2 of the id comes while start 1 runs a turn waiting on a
// question, with start 1's removal after it, or never (the hub drops a
// removal of an earlier start). The later start replaces the earlier one
// by itself: A's turn and question, read again by the new feed, end and
// stay ended under B.
func TestALaterStartWithoutARemovalReplacesTheEarlierOne(t *testing.T) {
	for name, removal := range map[string]bool{"removal after it": true, "no removal": false} {
		t.Run(name, func(t *testing.T) {
			l, items := liveTurn()
			r := newRig(t, t.TempDir(), Options{Waiting: l.waiting, SourceEnd: atEnd, Tick: 30 * time.Millisecond})
			defer r.close()
			r.session("s1", "codex", "/w", 4)
			r.term.SessionChanged(r.started("s1", 1))
			publishCodex(r, "s1", "n", 0, items...)
			_, run, req := liveIn(t, r)
			quiet(l)
			b := Incarnation{PID: 9, Started: t0.Add(time.Hour), Birth: "boot:9"}
			id, g := ConversationID(host, "s1", "n"), generation("s1", b)
			l.set(true, engine.Waiting{Session: "s1", Conversation: "n", Named: true})
			r.setInc("s1", b)
			r.term.SessionChanged(r.started("s1", 2))
			if removal {
				r.term.SessionRemoved("s1", 1)
			}
			underGeneration(t, r, id, g)
			time.Sleep(60 * time.Millisecond) // a tick or two
			for _, it := range [][]harness.Item{items[1:], items[:1]} {
				r.term.Published(engine.Published{Session: "s1", Adapter: "codex", Conversation: "n", Named: true,
					Mapped: true, Restoring: true, Items: it})
			}
			publishCodex(r, "s1", "n", 0)
			st := underGeneration(t, r, id, g)
			for _, u := range st.runs {
				if u.ConversationID == id && u.EndedAt == nil {
					t.Errorf("A's turn goes on under B: %+v", u)
				}
			}
			if open := openIn(st); len(open) != 0 {
				t.Errorf("A's question open under B: %v", open)
			}
			ended(t, r, run.ID, req.ID, g)
		})
	}
}

// Codex numbers its server requests afresh in each process: B asks a new
// question on its own turn under the id A's question had, with another
// occurrence. It is B's and open; A's stays closed.
func TestANewQuestionReusingAnOldIDIsTheNewProcesss(t *testing.T) {
	l, items := liveTurn()
	items[1].Question.Occurrence = "first"
	r := newRig(t, t.TempDir(), Options{Waiting: l.waiting, SourceEnd: atEnd, Tick: 30 * time.Millisecond})
	defer r.close()
	r.session("s1", "codex", "/w", 4)
	r.term.SessionChanged(r.started("s1", 1))
	publishCodex(r, "s1", "n", 0, items...)
	_, _, req := liveIn(t, r)
	quiet(l)
	r.term.SessionRemoved("s1", 1)
	r.flush()
	b := Incarnation{PID: 9, Started: t0.Add(time.Hour), Birth: "boot:9"}
	id, g := ConversationID(host, "s1", "n"), generation("s1", b)
	l.set(true, engine.Waiting{Session: "s1", Conversation: "n", Named: true})
	r.setInc("s1", b)
	r.term.SessionChanged(r.started("s1", 2))
	underGeneration(t, r, id, g)
	q := question("q", "turn-b")
	q.Question.Occurrence = "second"
	q.At = b.Started.Add(time.Minute)
	l.set(true, engine.Waiting{Session: "s1", Conversation: "n", Named: true, Requests: []engine.WaitingRequest{{ID: "q", Item: q}}})
	publishCodex(r, "s1", "n", 0, runningTurn("turn-b", b.Started), q)
	st := underGeneration(t, r, id, g)
	if open := openIn(st); len(open) != 1 || open[0] == req.ID {
		t.Fatalf("open %v; want B's one new question (A's was %s)", open, req.ID)
	}
}
