package terminal

import (
	"context"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/wire"
)

// The helper restarts while agent A runs a turn, with or without a
// question, and its first look for the process fails; the agent's feed
// sends the turn again as it replays its history. The process found next
// is the one the store names: the turn and question go on with their
// ids. One found in its place is another process: what the store held
// is A's and ends, also the turn sent again, and an idle B has no run;
// a turn B begins itself is B's.
func TestARestartWhoseFirstLookFailsKeepsTheTurn(t *testing.T) {
	for name, tc := range map[string]struct{ replaced, question, ownTurn, older bool }{
		"same process":                     {false, true, false, false},
		"replaced":                         {true, true, false, false},
		"replaced, no question":            {true, false, false, false},
		"replaced, with a turn of its own": {true, true, true, false},
		"replaced, an older turn replayed": {true, false, false, true},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			l, items := liveTurn()
			if !tc.question {
				items = items[:1]
				quiet(l)
			}
			r := newRig(t, dir, Options{Waiting: l.waiting, SourceEnd: atEnd})
			r.session("s1", "codex", "/w", 4)
			a := Incarnation{PID: 4, Started: t0.Add(4 * time.Second)}
			// An older process A0 was killed mid-turn and A resumed the chat.
			old := harness.Item{ID: "turn-0", TurnID: "turn-0", Kind: harness.KindTurn, At: t0,
				Turn: &harness.TurnBody{State: harness.StateRunning, Started: t0}}
			if tc.older {
				r.setInc("s1", Incarnation{PID: 3, Started: t0.Add(3 * time.Second)})
				publishCodex(r, "s1", "n", 0, old)
				r.setInc("s1", a)
				r.term.AgentRelaunched("s1")
				r.flush()
			}
			publishCodex(r, "s1", "n", 0, items...)
			id := ConversationID(host, "s1", "n")
			first := read(t, r.st)
			run := first.runs[first.convs[id].ActiveRunID]
			if run == nil {
				t.Fatal("A's turn is not running")
			}
			var req string
			if tc.question {
				_, _, q := liveIn(t, r)
				req = q.ID
			}
			r.close()

			projects := make(chan wire.SessionProject, 1)
			r = newRig(t, dir, Options{Waiting: l.waiting, SourceEnd: atEnd,
				ProjectChanged: func(_ string, _ int, project wire.SessionProject) {
					if project.ProjectMark != nil || project.ProjectName != "" {
						select {
						case projects <- project:
						default:
						}
					}
				},
			})
			defer r.close()
			r.session("s1", "codex", "/w", 4)
			r.noProcess("s1", 4)
			if tc.older {
				publishCodex(r, "s1", "n", 0, old) // replayed as never ended
			}
			publishCodex(r, "s1", "n", 0, items...) // the feed's replay
			select {
			case p := <-projects:
				t.Fatalf("project published before the process was identified: %+v", p)
			default:
			}
			if !tc.replaced {
				r.setInc("s1", a)
				publishCodex(r, "s1", "n", 0)
				select {
				case p := <-projects:
					if p.ProjectName != "w" || p.ProjectMark == nil {
						t.Fatalf("identified process has wrong project: %+v", p)
					}
				default:
					t.Fatal("no project after identifying the process")
				}
				if c, again, q := liveIn(t, r); c.Generation != generation("s1", a) || again.ID != run.ID || q.ID != req {
					t.Fatalf("after the restart: conversation in %s, run %s, request %s; want %s, %s in %s",
						c.Generation, again.ID, q.ID, run.ID, req, generation("s1", a))
				}
				return
			}
			quiet(l)
			b := Incarnation{PID: 9, Started: t0.Add(9 * time.Second)}
			if tc.ownTurn {
				newTurn(r, l)
				bFound(t, r, b, run.ID, req)
				return
			}
			r.setInc("s1", b)
			publishCodex(r, "s1", "n", 0)
			st := read(t, r.st)
			c := st.convs[id]
			if c.Generation != generation("s1", b) {
				t.Fatalf("conversation in %s, want B's %s", c.Generation, generation("s1", b))
			}
			for _, u := range st.runs {
				if u.ConversationID == id && u.EndedAt == nil {
					t.Fatalf("a run goes on for an idle B: %+v (A's was %s)", u, run.ID)
				}
			}
			if req != "" {
				ended(t, r, run.ID, req, generation("s1", b))
			}
			bd, err := r.term.Bind(context.Background(), id)
			if err != nil || bd.ActiveRun != "" || c.ActiveRunID != "" {
				t.Fatalf("idle B: active run in the record %q, binding %q, err %v", c.ActiveRunID, bd.ActiveRun, err)
			}
		})
	}
}
