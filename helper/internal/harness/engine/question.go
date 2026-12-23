package engine

import (
	"context"
	"fmt"
	"strings"

	"github.com/gettogo/togo/helper/internal/detect"
	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/inspection"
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
		a, other, ok := requestFor(pending, st.q, item.Inspection)
		if !ok && other {
			return harness.ActionResult{Result: harness.ResultFailed, Message: otherAsked, Reason: harness.ReasonChanged}, nil
		}
		if !ok {
			return harness.ActionResult{Result: harness.ResultFailed, Message: "The question is not waiting at the terminal", Reason: harness.ReasonClosed}, nil
		}
		raw, ok := decisionFor(st.q, st.chosen, a)
		if !ok {
			return harness.ActionResult{}, invalidArgs("the answer is not one of the question's options")
		}
		if item.NotCommand != "" && !sameTool(item.NotCommand, a) {
			return harness.ActionResult{Result: harness.ResultFailed, Message: otherAsked, Reason: harness.ReasonChanged}, nil
		}
		if !sameCommand(item.Inspection, a) && !denies(item, answers) {
			// Only its choices say that it is this question.
			return harness.ActionResult{Result: harness.ResultFailed, Message: inspection.NotWhole}, nil
		}
		sends = append(sends, send{a.RequestID, raw})
	}
	for _, sd := range sends {
		if err := e.cfg.Approvals.Answer(ctx, sd.id, sd.raw, wire.ByPhone); err != nil {
			return refusedByRequest(err), nil
		}
	}
	return harness.ActionResult{Result: harness.ResultApplied}, nil
}

// requestFor finds the single pending request that is question q. A
// request fits when it offers every option label of q (a text-only
// question needs a request that takes text and shows its prompt). Among
// fitting requests, those that show q's prompt are preferred; more than
// one left is ambiguous. When the agent's record names a command, about, a
// request for another one never fits; other says that there was one.
func requestFor(pending []wire.Approval, q harness.Question, about *wire.Inspection) (_ wire.Approval, other, ok bool) {
	var fit, named []wire.Approval
	for _, a := range pending {
		if otherCommand(about, a) {
			other = other || offersAll(a, q.Options)
			continue
		}
		shows := q.Prompt != "" && (strings.Contains(a.Title, q.Prompt) || strings.Contains(a.Snippet, q.Prompt) ||
			(a.Detail != nil && strings.Contains(*a.Detail, q.Prompt))) ||
			aboutCommand(about) && sameCommand(about, a)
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
		return wire.Approval{}, other, false
	}
	return fit[0], other, true
}

// otherAsked goes to a person whose answer is for a command that the
// dialog in the terminal does not ask about.
const otherAsked = "The terminal asks about something else. Answer it in the terminal."

// sameTool reports whether request a can be the dialog of tool, which runs
// no command: a names none, and Goose's, which has the same words for every
// call, shows that tool.
func sameTool(tool string, a wire.Approval) bool {
	if aboutCommand(a.Inspection) && a.Inspection.CompleteSource() {
		return false
	}
	shown, whole := detect.GooseTool(a.Snippet)
	return !detect.GooseAsks(a.Title) || !whole || shown == tool
}

func aboutCommand(i *wire.Inspection) bool { return i != nil && i.Kind == wire.SubjectCommand }

// sameCommand reports whether request a shows the command about names, all
// of it. A question about no command has none to compare.
func sameCommand(about *wire.Inspection, a wire.Approval) bool {
	if !aboutCommand(about) {
		return true
	}
	return aboutCommand(a.Inspection) && inspection.Whole(a.Inspection) && a.Inspection.Text == about.Text
}

// otherCommand reports whether a's own dialog or hook names a command, all
// of it, that is not the one about names.
func otherCommand(about *wire.Inspection, a wire.Approval) bool {
	return aboutCommand(about) && aboutCommand(a.Inspection) && a.Inspection.CompleteSource() &&
		inspection.Whole(a.Inspection) && a.Inspection.Text != about.Text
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
