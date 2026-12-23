package engine

import (
	"context"
	"testing"

	"github.com/gettogo/togo/helper/internal/panelock"
	"github.com/gettogo/togo/helper/internal/wire"
)

// The desktop has already pinned the ask when its phone copy opens.
// Deliver the open event between QuestionAt and Act, without racing a timer.
func TestClaudeHookTakesThePinnedAnswerAcrossItsFirstPhoneLink(t *testing.T) {
	const id, target = "s_hooklink01", "toolu_A"
	e, apr := hookEngine(t, id)
	got := hookFor(t, apr, id, func(ctx context.Context) ([]string, bool) {
		return apr.WaitQuestionFor(ctx, id, []string{"Overwrite?"}, target)
	})
	ctx, release, err := panelock.AcquireAnswers(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	s, err := e.served(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	q, ok := e.QuestionAt(ctx, id, target)
	if !ok || !q.Open || q.Print == "" {
		t.Fatal("the desktop could not pin the question")
	}
	// quietPub leaves delivery to us. Wait for the actual offer instead
	// of racing the grace timer with a synthetic open.
	var offer wire.Approval
	waitFor(t, func() bool {
		for _, a := range apr.Pending(id) {
			if a.OfferID != "" {
				offer = a
				return true
			}
		}
		return false
	})
	s.mu.Lock()
	owner := s.ownerLocked(offer)
	s.mu.Unlock()
	if owner != target {
		t.Fatal("the phone offer did not link to the pinned question")
	}

	ctx = WithQuestion(WithoutKeys(ctx), q.Print)
	res := answerAFrom(t, ctx, e, id)
	applied(t, res)
	if !res.Acknowledged {
		t.Fatal("the hook did not acknowledge the answer")
	}
	if answer := <-got; len(answer) != 1 || answer[0] != "Yes" {
		t.Fatalf("the hook received %v", answer)
	}
	refused(t, answerAFrom(t, ctx, e, id))
}
