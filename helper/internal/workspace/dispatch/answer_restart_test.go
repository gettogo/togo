package dispatch

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/approval"
	"github.com/gettogo/togo/helper/internal/workspace/terminal"
)

// readBack is the binder right after a helper restart: the conversation is
// only read back from the store until its session shows it again.
type readBack struct {
	*testRoster
	mu      sync.Mutex
	unknown time.Time
}

func (b *readBack) Bind(ctx context.Context, id string) (Binding, error) {
	b.mu.Lock()
	until := b.unknown
	b.mu.Unlock()
	if time.Now().Before(until) {
		return Binding{}, terminal.ErrUnknown
	}
	return b.testRoster.Bind(ctx, id)
}

// An answer that comes while the conversation is only read back waits for
// its session to show it again, as Stop does, rather than being refused.
func TestAnAnswerRightAfterARestartWaitsForTheConversation(t *testing.T) {
	r := newAnswerRig(t, "live")
	r.svc.Close()
	binder := &readBack{testRoster: r.roster, unknown: time.Now().Add(500 * time.Millisecond)}
	r.svc = Start(t.Context(), r.db, nil, binder, r.roster)
	r.svc.SetAnswers(r.apr, r.agent)
	t.Cleanup(r.svc.Close)
	r.agent.affirms = true
	r.answer(t, "k3", "once")
	wantState(t, r.receipt(t, "k3"), "applied", "")
}

func TestAQuestionInDoubtAfterRestartIsNotAnsweredElsewhere(t *testing.T) {
	r := newAnswerRig(t, "live")
	r.agent.q.InDoubt = true
	wantState(t, r.answer(t, "retry", "once"), "refused", approval.TypedInDoubt)
	if r.agent.sent() != 0 || r.find(t, "q1") == nil {
		t.Fatal("a question in doubt was sent or closed")
	}
}

// A question the engine cannot find right now is not said to be closed: it
// stays open in the record and can be answered once it is found.
func TestAQuestionThatCannotBeFoundNowIsNotClosed(t *testing.T) {
	r := newAnswerRig(t, "live")
	set := func(found bool) {
		r.agent.mu.Lock()
		r.agent.found = found
		r.agent.mu.Unlock()
	}
	set(false)
	wantState(t, r.answer(t, "early", "once"), "refused", answerNotReady)
	if r.agent.sent() != 0 || r.find(t, "q1") == nil {
		t.Fatal("a question not found was sent or closed")
	}
	set(true)
	r.agent.affirms = true
	r.answer(t, "again", "once")
	wantState(t, r.receipt(t, "again"), "applied", "")
}
