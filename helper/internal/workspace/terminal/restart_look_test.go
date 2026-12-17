package terminal

import (
	"context"
	"testing"
	"time"
)

// The helper restarts while agent A runs a turn, with or without a
// question, and its first look for the process fails; the agent's feed
// sends the turn again as it replays its history. The process found next
// is the one the store names: the turn and question go on with their
// ids. One found in its place is another process: what the store held
// is A's and ends, also the turn sent again, and an idle B has no run;
// a turn B begins itself is B's.
func TestARestartWhoseFirstLookFailsKeepsTheTurn(t *testing.T) {
	for name, tc := range map[string]struct{ replaced, question, ownTurn bool }{
		"same process":                     {false, true, false},
		"replaced":                         {true, true, false},
		"replaced, no question":            {true, false, false},
		"replaced, with a turn of its own": {true, true, true},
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

			r = newRig(t, dir, Options{Waiting: l.waiting, SourceEnd: atEnd})
			defer r.close()
			r.session("s1", "codex", "/w", 4)
			r.noProcess("s1", 4)
			publishCodex(r, "s1", "n", 0, items...) // the feed's replay
			if !tc.replaced {
				r.setInc("s1", a)
				publishCodex(r, "s1", "n", 0)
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
