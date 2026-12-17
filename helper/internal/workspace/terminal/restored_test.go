package terminal

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/engine"
	"github.com/gettogo/togo/helper/internal/session"
)

// started is the session as the hub publishes it at its run-th start,
// running. Every start reads the same creation time: the clock decides
// nothing. The registry observes it first, as the hub has it do before it
// publishes.
func (r *rig) started(id string, run int) session.Session {
	r.mu.Lock()
	info := r.info[id]
	info.CreatedAt, info.Run, info.Status = t0, run, "running"
	r.info[id] = info
	r.mu.Unlock()
	r.term.opt.Starts.Observe(id, run)
	return info
}

func runningTurn(id string, at time.Time) harness.Item {
	return harness.Item{ID: id, TurnID: id, Kind: harness.KindTurn, At: at,
		Turn: &harness.TurnBody{State: harness.StateRunning, Started: at}}
}

// underGeneration waits until the conversation is recorded under gen and
// returns what the store holds.
func underGeneration(t *testing.T, r *rig, id, gen string) state {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		r.flush()
		st := read(t, r.st)
		if c := st.convs[id]; c != nil && c.Generation == gen || time.Now().After(deadline) {
			return st
		}
	}
}

// The helper's own tmux server dies under a running turn that waits on a
// question, and the watcher reports the session removed. The person
// restores it under the same id: a tmux session created later, with
// another process. Resumed, the chat goes on in the same conversation
// under the new process, whose feed reads A's turn again as never ended;
// started fresh, the new chat is a conversation of its own and the old
// one stays ended. A's turn and question end either way, the new
// process's own turn can be acted on, and a session removed and restored
// again comes back again.
func TestARestoredSessionComesBack(t *testing.T) {
	for name, resume := range map[string]bool{"resumed": true, "fresh": false} {
		t.Run(name, func(t *testing.T) {
			l, items := liveTurn()
			r := newRig(t, t.TempDir(), Options{Waiting: l.waiting, SourceEnd: atEnd})
			defer r.close()
			r.session("s1", "codex", "/w", 4)
			r.term.SessionChanged(r.started("s1", 1))
			publishCodex(r, "s1", "n", 0, items...)
			_, run, req := liveIn(t, r)
			old := ConversationID(host, "s1", "n")
			for round := 1; round <= 2; round++ {
				quiet(l)
				r.term.SessionRemoved("s1", round)
				r.flush()
				if c := read(t, r.st).convs[old]; c == nil || c.Availability != "ended" {
					t.Fatalf("round %d: removed, the chat is %+v; want it ended", round, c)
				}
				b := Incarnation{PID: 10 + round, Started: t0.Add(time.Duration(round) * time.Hour), Birth: fmt.Sprintf("boot:%d", round)}
				native := "n"
				if !resume {
					native = fmt.Sprintf("n%d", round)
				}
				// The new process's chat, as its engine reads what it waits on.
				l.set(true, engine.Waiting{Session: "s1", Conversation: native, Named: true})
				r.setInc("s1", b)
				r.term.SessionChanged(r.started("s1", round+1))
				if resume {
					// Its past is read again over two batches, A's question and turn as
					// never ended in the second.
					for _, it := range [][]harness.Item{items[1:], items[:1]} {
						r.term.Published(engine.Published{Session: "s1", Adapter: "codex", Conversation: "n", Named: true,
							Mapped: true, Restoring: true, Items: it})
					}
				}
				id, g := ConversationID(host, "s1", native), generation("s1", b)
				if resume {
					// Idle once its past is read: nothing runs.
					publishCodex(r, "s1", native, 0)
					for _, u := range underGeneration(t, r, id, g).runs {
						if u.ConversationID == id && u.EndedAt == nil {
							t.Fatalf("round %d: a run goes on for an idle new process: %+v", round, u)
						}
					}
				}
				own := runningTurn(fmt.Sprintf("turn-b%d", round), b.Started.Add(time.Minute))
				publishCodex(r, "s1", native, 0, own)
				st := underGeneration(t, r, id, g)
				c := st.convs[id]
				if c == nil || c.Availability != "online" || c.Generation != g {
					t.Fatalf("round %d: restored, the chat is %+v; want it online under %s", round, c, g)
				}
				if now := st.runs[c.ActiveRunID]; now == nil || now.EndedAt != nil || now.Generation != g {
					t.Fatalf("round %d: the new process's turn is %+v; want it running under %s", round, now, g)
				}
				for _, u := range st.runs {
					if u.ConversationID == id && u.EndedAt == nil && u.ID != c.ActiveRunID {
						t.Fatalf("round %d: a run of the old process goes on: %+v", round, u)
					}
				}
				if bd, err := r.term.Bind(context.Background(), id); err != nil || !bd.Complete || bd.ActiveRun != own.ID {
					t.Fatalf("round %d: binding %+v %v; want the new process's %s", round, bd, err, own.ID)
				}
				if resume && round == 1 {
					ended(t, r, run.ID, req.ID, g)
				}
				if !resume {
					if o := st.convs[old]; o == nil || o.Availability != "ended" {
						t.Fatalf("round %d: the old chat is %+v; want it ended", round, o)
					}
					if open := openIn(st); len(open) != 0 {
						t.Fatalf("round %d: requests still open: %v", round, open)
					}
				}
			}
		})
	}
}

// Late word from before the removal, in the same reading as the removal
// or as the restore: the hub's session event of the removed start, a
// batch its engine published, and the removal of that start again (a
// listing taken before the restore). None brings the removed chat back or
// ends the restored one; only a later start of the id comes back.
func TestAStragglerNeverRevivesARemovedSession(t *testing.T) {
	r := newRig(t, t.TempDir(), Options{SourceEnd: atEnd})
	defer r.close()
	r.session("s1", "codex", "/w", 4)
	before := r.started("s1", 1)
	r.term.SessionChanged(before)
	publishCodex(r, "s1", "n", 0, runningTurn("turn-1", t0))
	id := ConversationID(host, "s1", "n")

	r.term.SessionRemoved("s1", 1)
	r.term.SessionChanged(before)
	r.term.Published(engine.Published{Session: "s1", Adapter: "codex", Conversation: "n", Named: true, Mapped: true,
		Items: []harness.Item{runningTurn("turn-1", t0)}})
	r.flush()
	if c := read(t, r.st).convs[id]; c == nil || c.Availability != "ended" {
		t.Fatalf("late word brought the removed chat back: %+v", c)
	}

	b := Incarnation{PID: 9, Started: t0.Add(time.Hour), Birth: "boot:9"}
	r.setInc("s1", b)
	gone := before
	gone.Status = "ended"
	r.term.SessionChanged(r.started("s1", 2))
	r.term.SessionChanged(gone)
	r.term.SessionRemoved("s1", 1)
	publishCodex(r, "s1", "n", 0, runningTurn("turn-2", b.Started))
	g := generation("s1", b)
	c := underGeneration(t, r, id, g).convs[id]
	if c == nil || c.Availability != "online" || c.Generation != g {
		t.Fatalf("restored, the chat is %+v; want it online under %s", c, g)
	}
}

// The restored session's chat is shown from what it waits on and a tick
// passes before its feed reads the past again, A's question and turn as
// never ended, and then goes idle. Whenever they come, they are A's: no
// run goes on under B, and A's run and question end.
func TestThePastReadLateIsNeverTheNewProcesss(t *testing.T) {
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
	l.set(true, engine.Waiting{Session: "s1", Conversation: "n", Named: true})
	r.setInc("s1", b)
	r.term.SessionChanged(r.started("s1", 2))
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
			t.Errorf("A's turn brought back under B: %+v", u)
		}
	}
	if open := openIn(st); len(open) != 0 {
		t.Errorf("A's question open under B: %v", open)
	}
	ended(t, r, run.ID, req.ID, g)
}
