package terminal

import (
	"context"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/workspace/store"
)

// A new chat is shown in a running turn while the first look fails, and the
// process found next reads a start around that moment. In the second it was
// shown in, the start cannot tell the process that ran the turn from one
// that took its place, so the reader sees the turn stopped and a stop of it
// reaches nobody; the agent's next word on the turn brings it back, under
// the process found, and that run can be stopped. A start in the second
// before is the same process, and the turn goes on.
func TestATurnShownInTheSecondItsProcessBegan(t *testing.T) {
	for _, tc := range []struct {
		name  string
		start func(shown time.Time) time.Time
		kept  bool
	}{
		{"the second before", func(s time.Time) time.Time { return s.Truncate(time.Second).Add(-10 * time.Millisecond) }, true},
		{"the same second, before it was shown", func(s time.Time) time.Time { return s.Truncate(time.Second) }, false},
		{"the same moment", func(s time.Time) time.Time { return s }, false},
		{"the same second, after it was shown", func(s time.Time) time.Time { return s.Truncate(time.Second).Add(time.Second - 1) }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			l, items := liveTurn()
			quiet(l)
			r := newRig(t, t.TempDir(), Options{Waiting: l.waiting, SourceEnd: atEnd})
			defer r.close()
			r.session("s1", "codex", "/w", 4)
			r.noProcess("s1", 4)
			publishCodex(r, "s1", "n", 0, items[0])
			id := ConversationID(host, "s1", "n")
			before := read(t, r.st).convs[id]
			if before == nil || before.ActiveRunID == "" {
				t.Fatalf("no running turn: %+v", before)
			}
			run := read(t, r.st).runs[before.ActiveRunID]
			shown := make(chan time.Time, 1)
			if err := r.term.ask(context.Background(), func() { shown <- r.term.convs[id].shownAt }); err != nil {
				t.Fatal(err)
			}
			inc := Incarnation{PID: 4, Started: tc.start((<-shown).Round(0)), Birth: "boot:4"}
			r.setInc("s1", inc)
			publishCodex(r, "s1", "n", 0)
			c := read(t, r.st).convs[id]
			if c.Generation != generation("s1", inc) {
				t.Fatalf("generation %s, want the process found", c.Generation)
			}
			if tc.kept {
				if c.ActiveRunID != run.ID {
					t.Fatalf("active run %q, want %s going on", c.ActiveRunID, run.ID)
				}
				return
			}
			if c.ActiveRunID != "" {
				t.Fatalf("run %s goes on under a process that may be another", c.ActiveRunID)
			}
			for _, gen := range []string{before.Generation, c.Generation} {
				rc, err := r.st.Accept(t.Context(), "phone", "stop-"+gen, store.Stop{ConversationID: id, Generation: gen, RunID: run.ID, RunRev: run.Rev})
				if err != nil || rc.State != "refused" && rc.Reason != "run_ended" {
					t.Fatalf("a stop of the ended turn is %s, %s: %v", rc.State, rc.Reason, err)
				}
			}
			if work, err := r.st.Select(t.Context(), 10); err != nil || len(work) != 0 {
				t.Fatalf("a stop of the ended turn is to be delivered: %+v %v", work, err)
			}
			next := items[0]
			next.Turn = &harness.TurnBody{State: harness.StateRunning, Started: t0}
			publishCodex(r, "s1", "n", 0, next)
			c = read(t, r.st).convs[id]
			b, err := r.term.Bind(context.Background(), id)
			if err != nil || !b.Complete || b.ActiveRun != "turn-1" || c.ActiveRunID == "" || c.ActiveRunID == run.ID {
				t.Fatalf("after the agent's next word: active run %q, binding %+v %v", c.ActiveRunID, b, err)
			}
		})
	}
}
