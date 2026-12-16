package dispatch

import (
	"context"
	"sync"
	"testing"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/engine"
	"github.com/gettogo/togo/helper/internal/panelock"
)

// seqAgent is the engine whose question item reads differently from one
// read to the next: reads[i] on the i-th read, the last one from then on.
type seqAgent struct {
	*fakeAgent
	mu    sync.Mutex
	reads []engine.Question
	n     int
}

func (a *seqAgent) QuestionAt(ctx context.Context, session, _ string) (engine.Question, bool) {
	if !panelock.HoldsAnswers(ctx, session) {
		return engine.Question{}, false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	q := a.reads[min(a.n, len(a.reads)-1)]
	a.n++
	return q, true
}

// The question changes between two reads under the lock: what the answer
// was admitted for is the first, and it never goes to the second.
func TestThePinIsWhatThePersonSaw(t *testing.T) {
	r := newAnswerRig(t, "live")
	seen := asShown(engine.Question{First: "0", Open: true, Print: "seen"})
	other := asShown(engine.Question{First: "different", Open: true, Print: "other"})
	agent := &seqAgent{fakeAgent: r.agent, reads: []engine.Question{seen, other}}
	r.svc.SetAnswers(r.apr, agent)
	r.answer(t, "k3", "once")
	if n := r.agent.sent(); n != 0 {
		t.Fatalf("%d answers reached the agent: %s", n, r.agent.calls[0].Args["answers"])
	}
}

// The question item under the lock asks something other than the person
// was shown, before the store has caught up: nothing is admitted.
func TestAQuestionNotTheOneShownIsNotAnswered(t *testing.T) {
	for name, q := range map[string]engine.Question{
		"prompt": func() engine.Question {
			q := asShown(engine.Question{First: "0", Open: true})
			q.Prompt = "Delete everything?"
			return q
		}(),
		"label": func() engine.Question {
			q := asShown(engine.Question{First: "0", Open: true})
			q.Options = []harness.Choice{{ID: "once", Label: "Always"}, {ID: "deny", Label: "Deny"}}
			return q
		}(),
	} {
		t.Run(name, func(t *testing.T) {
			r := newAnswerRig(t, "live")
			r.agent.q = q
			wantState(t, r.answer(t, "k3", "once"), "refused", requestChanged)
			if n := r.agent.sent(); n != 0 {
				t.Fatalf("%d answers reached the agent", n)
			}
		})
	}
}
