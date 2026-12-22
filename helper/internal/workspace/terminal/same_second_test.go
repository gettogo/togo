package terminal

import (
	"context"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/workspace/store"
)

// A new chat is shown in a running turn while the first look fails, and the
// process found next reads a start around that moment. A start reads up to
// a second early, so one less than that before the turn was shown may be of
// a process that took the first one's place after it: the reader sees the
// turn stopped and a stop of it reaches nobody; the agent's next word on
// the turn brings it back, under the process found, and that run can be
// stopped. An earlier start is the same process, and the turn goes on.
func TestATurnShownInTheSecondItsProcessBegan(t *testing.T) {
	for _, tc := range []struct {
		name  string
		start func(shown time.Time) time.Time
		kept  bool
	}{
		{"well before it was shown", func(s time.Time) time.Time { return s.Add(-1200 * time.Millisecond) }, true},
		// Shown at 10.100, really begun at 10.200, booted at a fraction of
		// .800: the start reads 9.400.
		{"a replacement that reads before it was shown", func(s time.Time) time.Time { return s.Add(-700 * time.Millisecond) }, false},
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

// What a start can say of a turn shown at 10.100, by the clock and by how
// far the clock was moved since.
func TestBeganBefore(t *testing.T) {
	at := func(ms int) time.Time { return t0.Add(time.Duration(ms) * time.Millisecond) }
	for _, c := range []struct {
		started int
		moved   time.Duration
		want    bool
	}{
		{10_000, 0, false},
		{9_990, 0, false}, // may have begun at 10.989
		{9_400, 0, false}, // may have begun at 10.399
		{9_091, 0, false},
		{9_089, 0, true},                        // began by 10.099 at the latest
		{8_600, -500 * time.Millisecond, false}, // read by a clock set back
		{8_600, 500 * time.Millisecond, false},
		{8_500, -500 * time.Millisecond, true},
	} {
		if got := beganBefore(at(c.started), at(10_100), c.moved); got != c.want {
			t.Errorf("start %d, clock moved %v: %v, want %v", c.started, c.moved, got, c.want)
		}
	}
}
