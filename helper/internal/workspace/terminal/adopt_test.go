package terminal

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/engine"
	"github.com/gettogo/togo/helper/internal/wire/workspace"
	"github.com/gettogo/togo/helper/internal/workspace/store"
)

// liveTurn is a Codex chat in a running turn that waits on question q.
func liveTurn() (*live, []harness.Item) {
	l := &live{}
	q := question("q", "turn-1")
	l.set(true, engine.Waiting{Session: "s1", Conversation: "n", Named: true, Requests: []engine.WaitingRequest{{ID: "q", Item: q}}})
	turn := harness.Item{ID: "turn-1", TurnID: "turn-1", Kind: harness.KindTurn, At: t0,
		Turn: &harness.TurnBody{State: harness.StateRunning, Started: t0}}
	return l, []harness.Item{turn, q}
}

// liveIn is the conversation's active run and its one open request as
// the store holds them, failing when either is missing.
func liveIn(t *testing.T, r *rig) (*workspace.Conversation, *workspace.Run, *workspace.Request) {
	t.Helper()
	st := read(t, r.st)
	c := st.convs[ConversationID(host, "s1", "n")]
	if c == nil || c.ActiveRunID == "" {
		t.Fatalf("no active run: %+v", c)
	}
	run := st.runs[c.ActiveRunID]
	open := openIn(st)
	if run == nil || run.EndedAt != nil || len(open) != 1 {
		t.Fatalf("run %+v, open requests %v; want the run going on and one open request", run, open)
	}
	return c, run, st.requests[open[0]]
}

// The first look for the agent's process fails while its turn is already
// shown, waiting on a question; the next look finds it. It is the process
// that was there all along: its run and question go on under its own
// generation, with the same ids, answerable and stoppable once, and a
// follower never sees the run stopped or the question closed. A look that
// fails later changes nothing either.
func TestAProcessFoundLateKeepsItsLiveTurn(t *testing.T) {
	l, items := liveTurn()
	r := newRig(t, t.TempDir(), Options{Waiting: l.waiting, SourceEnd: atEnd})
	defer r.close()
	r.session("s1", "codex", "/w", 4)
	inc := Incarnation{PID: 4, Started: t0.Add(4 * time.Second), Birth: "boot:404"}
	r.mu.Lock()
	delete(r.inc, "s1") // the first look finds no process
	r.mu.Unlock()
	publishCodex(r, "s1", "n", 0, items...)
	_, run, req := liveIn(t, r)
	if b, err := r.term.Bind(context.Background(), ConversationID(host, "s1", "n")); err != nil || b.Complete {
		t.Fatalf("acting on a process not known: %+v %v", b, err)
	}
	from, err := r.st.Head(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	r.setInc("s1", inc) // the next look finds it
	publishCodex(r, "s1", "n", 0)
	c, after, q := liveIn(t, r)
	want := generation("s1", inc)
	if c.Generation != want || after.ID != run.ID || q.ID != req.ID || after.Generation != want || q.Generation != want {
		t.Fatalf("conversation in %s, run %s in %s, request %s in %s; want %s and %s in %s",
			c.Generation, after.ID, after.Generation, q.ID, q.Generation, run.ID, req.ID, want)
	}
	ev, err := r.st.Follow(t.Context(), store.FollowRequest{After: from})
	if err != nil {
		t.Fatal(err)
	}
	if ev != nil {
		for _, it := range decode(t, ev.Put) {
			switch v := it.(type) {
			case *workspace.Run:
				if v.EndedAt != nil {
					t.Fatalf("a follower saw run %s end: %+v", v.ID, v)
				}
			case *workspace.Request:
				if v.State != "open" {
					t.Fatalf("a follower saw request %s %s", v.ID, v.State)
				}
			}
		}
	}
	b, err := r.term.Bind(context.Background(), c.ID)
	if err != nil || !b.Complete || b.Generation != want || b.ActiveRun != "turn-1" || !slices.Equal(b.OpenRequests, []string{"q"}) {
		t.Fatalf("binding %+v %v; want it complete in %s with turn-1 and q", b, err, want)
	}

	r.mu.Lock()
	delete(r.inc, "s1") // a later look fails
	r.mu.Unlock()
	publishCodex(r, "s1", "n", 0)
	if c, again, q := liveIn(t, r); c.Generation != want || again.ID != run.ID || q.ID != req.ID {
		t.Fatalf("after a failed look: conversation in %s, run %s, request %s", c.Generation, again.ID, q.ID)
	}
}
