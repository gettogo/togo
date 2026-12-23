package dispatch

import (
	"sync"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/wire"
)

// Another ask takes over just as the form folds for submission. The
// screen still proves the choice, but Enter would confirm a stale pin.
func TestAnOMPLinkTakenOverBeforeEnterStopsSubmission(t *testing.T) {
	r := oneOMP(t, "one", "v19/ask-open")
	in := ompAnswer(r.request(t, true), "color", "Green")
	offer := r.WaitPending(1, 20*time.Second)[0]
	p := wire.AskParams{SessionID: &r.ID, Title: offer.Title, Plain: true}
	for _, option := range offer.Options {
		p.Options = append(p.Options, option.Label)
	}

	var folded sync.WaitGroup
	var replacement string
	tabs := 0
	r.react = func(key string) bool {
		if key != "Tab" {
			return false
		}
		tabs++
		if tabs != 2 {
			return false
		}
		// Let the key return. OMP draws Submit only once the engine
		// sees the new link, so Enter checks that exact state.
		folded.Go(func() {
			other, _ := r.Approvals.OpenAsk(t.Context(), p)
			replacement = other.RequestID
			r.waitAsk(t, func(id string, q *harness.QuestionBody) bool {
				return id == "ask-call_1" && q != nil && q.RequestID == replacement
			})
			r.show("v19/ask-submit")
		})
		return true
	}
	got := r.submit(t, "k1", in)
	folded.Wait()
	r.wantKeys(t, "Down", "Space", "Tab", "BTab", "BTab", "Tab")
	wantState(t, got, "uncertain", "delivery_unknown")
	if _, ok := r.Approvals.Waiting(replacement); !ok {
		t.Fatal("the replacement ask was closed")
	}
}
