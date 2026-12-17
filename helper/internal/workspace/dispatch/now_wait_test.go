package dispatch

import (
	"context"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/workspace/store"
)

// flakyRoster passes the first pass binds and then, for fail more, gives
// the binding of a look that could not finish this time: incomplete and
// passing, as terminal.Bind does when the end of the record or the
// process could not be read.
type flakyRoster struct {
	*testRoster
	mu         sync.Mutex
	pass, fail int
}

func (f *flakyRoster) Bind(ctx context.Context, id string) (Binding, error) {
	b, err := f.testRoster.Bind(ctx, id)
	f.mu.Lock()
	defer f.mu.Unlock()
	switch {
	case f.pass > 0:
		f.pass--
	case f.fail > 0:
		f.fail--
		b.Complete, b.Passing, b.Reason = false, true, "the end of the agent's record could not be read this time"
	}
	return b, err
}

func (f *flakyRoster) arm(pass, fail int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pass, f.fail = pass, fail
}

// An accepted "now" send meets a moment in which it cannot go yet: the
// lane is sampling the pane, or a look at the agent could not finish.
// Neither says the agent is not there. The send waits, goes once, and
// is not withdrawn as not sent.
func TestAcceptedNowSendWaitsOutAMomentaryNo(t *testing.T) {
	for _, moment := range []string{"pane sampled", "look unfinished"} {
		t.Run(moment, func(t *testing.T) {
			r := newRig(t, false, nil)
			r.lane.Handback()
			f := &flakyRoster{testRoster: &testRoster{}}
			f.set(r.bind.b)
			s := Start(t.Context(), r.db, r.Engine, f, f)
			t.Cleanup(s.Close)
			l := waitForLane(t, s, "chat")
			ctx := t.Context()
			if moment == "pane sampled" {
				// The lane's own editor sample holds the writer, as run
				// does while it reads the pane.
				l.writing.Lock()
				time.AfterFunc(400*time.Millisecond, l.writing.Unlock)
			} else {
				// Admission sees the agent; the next looks do not finish.
				f.arm(1, 3)
			}
			send := store.Send{ConversationID: "chat", Generation: "g", Mode: "now", Content: &store.Content{Text: "early"}}
			got, err := s.Command(ctx, "owner", "early", send)
			if err != nil || got.State != "accepted" {
				t.Fatal(got, err)
			}
			r.waitStatus(t, "early", "applied")
			if !slices.Equal(r.Term.Submitted(), []string{"early"}) {
				t.Fatal("typed", r.Term.Submitted())
			}
		})
	}
}
