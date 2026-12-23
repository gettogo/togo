package engine

import (
	"context"
	"fmt"
	"strings"

	"github.com/gettogo/togo/helper/internal/approval"
	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/wire"
)

// answerQuestion answers a question item through the pending approvals
// that are its questions: for each answered question, the one request
// whose options carry every option of it (and, when the agent puts it
// there, its prompt). Options are matched by label; typed text goes only to
// a request that takes text. One request picks one option, so a question
// answered with several values must be finished in the terminal. Nothing
// is ever sent to another request: a missing or answered item, no
// matching request, or two that both match all fail.
func (e *Engine) answerQuestion(ctx context.Context, s *sess, target string, answers map[string][]string) (harness.ActionResult, error) {
	item, res, err := e.openQuestion(ctx, s, target)
	if item == nil {
		return res, err
	}
	type step struct {
		q      harness.Question
		chosen string
	}
	var steps []step
	for _, qu := range item.Questions {
		vals := nonEmpty(answers[qu.ID])
		switch {
		case len(vals) == 0:
			continue
		case len(vals) > 1:
			return harness.ActionResult{Result: harness.ResultFailed, Message: "Several answers to one question can only be given in the terminal"}, nil
		}
		steps = append(steps, step{qu, vals[0]})
	}
	if len(steps) == 0 {
		return harness.ActionResult{}, invalidArgs("answers names no question of this item")
	}
	type send struct{ id, raw string }
	var sends []send
	pending := e.cfg.Approvals.Pending(s.id)
	for _, st := range steps {
		a, ok := requestFor(pending, st.q)
		if !ok {
			return harness.ActionResult{Result: harness.ResultFailed, Message: "The question is not waiting at the terminal", Reason: harness.ReasonClosed}, nil
		}
		raw, ok := decisionFor(st.q, st.chosen, a)
		if !ok {
			return harness.ActionResult{}, invalidArgs("the answer is not one of the question's options")
		}
		sends = append(sends, send{a.RequestID, raw})
	}
	if item.ShowsWhole() {
		ctx = approval.WithShown(ctx)
	}
	for _, sd := range sends {
		if err := e.cfg.Approvals.Answer(ctx, sd.id, sd.raw, wire.ByPhone); err != nil {
			return harness.ActionResult{Result: harness.ResultFailed, Message: "The answer was not accepted"}, nil
		}
	}
	return harness.ActionResult{Result: harness.ResultApplied}, nil
}

// requestFor finds the single pending request that is question q. A
// request fits when it offers every option label of q (a text-only
// question needs a request that takes text and shows its prompt). Among
// fitting requests, those that show q's prompt are preferred; more than
// one left is ambiguous.
func requestFor(pending []wire.Approval, q harness.Question) (wire.Approval, bool) {
	var fit, named []wire.Approval
	for _, a := range pending {
		shows := q.Prompt != "" && (strings.Contains(a.Title, q.Prompt) || strings.Contains(a.Snippet, q.Prompt) ||
			(a.Detail != nil && strings.Contains(*a.Detail, q.Prompt)))
		if len(q.Options) == 0 {
			if a.AllowText && shows {
				fit = append(fit, a)
			}
			continue
		}
		if !offersAll(a, q.Options) {
			continue
		}
		fit = append(fit, a)
		if shows {
			named = append(named, a)
		}
	}
	if len(named) > 0 {
		fit = named
	}
	if len(fit) != 1 {
		return wire.Approval{}, false
	}
	return fit[0], true
}

func offersAll(a wire.Approval, choices []harness.Choice) bool {
	for _, c := range choices {
		if _, ok := optionN(a, c.Label); !ok {
			return false
		}
	}
	return true
}

func optionN(a wire.Approval, label string) (int, bool) {
	for _, o := range a.Options {
		if o.Label == label {
			return o.N, true
		}
	}
	return 0, false
}

// decisionFor maps a chosen option id of q to the request's option by
// label, or to typed text when both the question and the request take it.
func decisionFor(q harness.Question, chosen string, a wire.Approval) (string, bool) {
	for _, o := range q.Options {
		if o.ID == chosen {
			n, ok := optionN(a, o.Label)
			return fmt.Sprintf("option:%d", n), ok
		}
	}
	if (q.AllowText || len(q.Options) == 0) && a.AllowText {
		return "text:" + chosen, true
	}
	return "", false
}
