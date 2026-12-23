package engine

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"

	"github.com/gettogo/togo/helper/internal/approval"
	"github.com/gettogo/togo/helper/internal/harness"
)

// questionHook delivers answers to a blocking AskUserQuestion hook.
type questionHook interface {
	AnswerQuestion(sessionID string, prompts []string, answers map[string]string) bool
}

// untied is why an answer was not given to a waiting hook.
const untied = "The question waiting cannot be told apart from another one. Answer it in the terminal"

// questionHookFor delivers answers only to the hook of the one ask target,
// and says whether it took them (approval.Store.AnswerQuestionFor).
type questionHookFor interface {
	AnswerQuestionFor(sessionID, target string, prompts, choices []string, workspace bool) (waiting, taken, other bool)
}

// byPrompt is choices keyed by question text, for a hook store that only
// takes that; it stands only when no two questions read the same.
func byPrompt(prompts, choices []string) map[string]string {
	m := make(map[string]string, len(prompts))
	for i, p := range prompts {
		m[p] = choices[i]
	}
	return m
}

// sameText reports two questions reading the same.
func sameText(prompts []string) bool {
	seen := map[string]bool{}
	for _, p := range prompts {
		if seen[p] {
			return true
		}
		seen[p] = true
	}
	return false
}

// askKeyer answers Claude Code's question dialog with keys.
type askKeyer interface {
	AnswerAsk(ctx context.Context, sessionID string, answers []approval.AskAnswer) error
}

// choiceKeyer answers a selection dialog detect.ParseChoice reads (omp's
// ask, clack lists) with keys.
type choiceKeyer interface {
	AnswerChoice(ctx context.Context, sessionID string, answers []approval.AskAnswer) error
}

// answerClaudeQuestion answers every question of a Claude Code
// AskUserQuestion item. A waiting PermissionRequest hook takes the answers
// as the tool's updatedInput (nothing is typed, line breaks are kept);
// otherwise the dialog is driven with keys, read back step by step.
func (e *Engine) answerClaudeQuestion(ctx context.Context, s *sess, target string, answers map[string][]string) (harness.ActionResult, error) {
	q, res, err := e.openQuestion(ctx, s, target)
	if q == nil {
		return res, err
	}
	if !takesText(q) && withoutKeys(ctx) {
		return harness.ActionResult{Result: harness.ResultFallback, Message: noKeys}, nil
	}
	if !takesText(q) {
		// Not an AskUserQuestion dialog but a menu Claude draws for a
		// tool (ExitPlanMode's "Would you like to proceed?"): the prompt
		// the watcher found on screen is the question, answered by its
		// keys.
		return e.answerQuestion(ctx, s, target, answers)
	}
	keyed, prompts, texts, err := keyedAnswers(q, answers)
	if err != nil {
		return harness.ActionResult{}, err
	}
	if h, ok := e.cfg.Approvals.(questionHookFor); ok {
		// Only the hook of the very ask the person saw takes the answer:
		// the same prompts asked again are another ask. The workspace
		// waits to see the hook take it: its proof.
		waiting, taken, other, err := e.handToHook(ctx, h, s.id, target, prompts, texts)
		if err != nil {
			return rejectedHandoff(err), nil
		}
		switch {
		case taken:
			return harness.ActionResult{Result: harness.ResultApplied, Acknowledged: true}, nil
		case waiting && withoutKeys(ctx):
			// The hook holds the answers but did not read them in time: it
			// may still, so whether they reached the agent cannot be told,
			// and no keys follow.
			return harness.ActionResult{Result: harness.ResultFailed, Reason: harness.ReasonDoubt, Message: "The answer was not confirmed"}, nil
		case waiting:
			return harness.ActionResult{Result: harness.ResultApplied}, nil
		case other:
			// The hook waiting is another ask's, or cannot be told from
			// one: nothing is handed over, and no keys go into its dialog.
			return harness.ActionResult{Result: harness.ResultFailed, Message: untied, Reason: harness.ReasonUntied}, nil
		}
	} else if h, ok := e.cfg.Approvals.(questionHook); ok && h.AnswerQuestion(s.id, prompts, byPrompt(prompts, texts)) {
		return harness.ActionResult{Result: harness.ResultApplied}, nil
	}
	if sameText(prompts) {
		// Questions that read the same cannot be told apart on the screen
		// either: no keys are typed into the form.
		return harness.ActionResult{Result: harness.ResultFailed, Message: untied, Reason: harness.ReasonUntied}, nil
	}
	if withoutKeys(ctx) {
		return harness.ActionResult{Result: harness.ResultFallback, Message: noKeys}, nil
	}
	k, ok := e.cfg.Approvals.(askKeyer)
	if !ok {
		return harness.ActionResult{Result: harness.ResultFallback}, nil
	}
	return keyedResult(k.AnswerAsk(ctx, s.id, keyed))
}

// answerScreenQuestion answers every question of an item whose dialog is
// on screen as a selection list (the screen_answer builtin): the keys move
// the cursor, toggle, type and submit, read back after every step. The
// adapter's record of the answer closes the item, as when the user answers
// at the terminal.
func (e *Engine) answerScreenQuestion(ctx context.Context, s *sess, target string, answers map[string][]string) (harness.ActionResult, error) {
	q, res, err := e.openQuestion(ctx, s, target)
	if q == nil {
		return res, err
	}
	if withoutKeys(ctx) {
		return harness.ActionResult{Result: harness.ResultFallback, Message: noKeys}, nil
	}
	keyed, prompts, _, err := keyedAnswers(q, answers)
	if err != nil {
		return harness.ActionResult{}, err
	}
	if sameText(prompts) {
		// Which question a key goes to cannot be told on the screen.
		return harness.ActionResult{Result: harness.ResultFailed, Message: untied, Reason: harness.ReasonUntied}, nil
	}
	// Still open once the pane is ours: an answer that waited behind
	// another device's is not typed into a follow-up asking the same.
	// Read again once the pane is held, on purpose: still open, and still
	// the very question the keys were built from, not one asked anew.
	built := pinnedTo(ctx)
	open := func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		it, ok := e.log.Get(s.id, target)
		return ok && it.Question != nil && len(it.Question.Answered) == 0 && (built == "" || s.answerPrintLocked(it) == built)
	}
	if k, ok := e.cfg.Approvals.(openChoiceKeyer); ok {
		// One answer per question at a time: the driver gives the pane
		// back while omp records a form's answer, and a second device's
		// answer must not drive the dialog that follows meanwhile.
		key := s.id + "\x00" + target
		if _, busy := answersInFlight.LoadOrStore(key, true); busy {
			return harness.ActionResult{Result: harness.ResultFailed, Message: "Another answer to this question is being sent"}, nil
		}
		defer answersInFlight.Delete(key)
		return keyedResult(k.AnswerChoiceOpen(ctx, s.id, keyed, open))
	}
	k, ok := e.cfg.Approvals.(choiceKeyer)
	if !ok {
		return harness.ActionResult{Result: harness.ResultFallback}, nil
	}
	return keyedResult(k.AnswerChoice(ctx, s.id, keyed))
}

// answersInFlight holds the questions an answer is being sent to.
var answersInFlight sync.Map

// openChoiceKeyer is a choiceKeyer that checks the question is still open
// once it holds the pane, and confirms a form's answer by its closing.
type openChoiceKeyer interface {
	AnswerChoiceOpen(ctx context.Context, sessionID string, answers []approval.AskAnswer, open func() bool) error
}

// takesText reports an AskUserQuestion item: every question of one takes
// typed words (Claude's "Type something" row).
func takesText(q *harness.QuestionBody) bool {
	for _, qu := range q.Questions {
		if qu.AllowText {
			return true
		}
	}
	return false
}

// keyedAnswers checks an answer action's values against the item's
// questions and turns them into one AskAnswer per question: the labels
// chosen, or typed text where the question takes it. Every question must
// be answered; a single-choice question takes one answer.
func keyedAnswers(q *harness.QuestionBody, answers map[string][]string) (keyed []approval.AskAnswer, prompts []string, texts []string, err error) {
	for _, qu := range q.Questions {
		vals := nonEmpty(answers[qu.ID])
		// Only omp's form says of a question whether it is required, among
		// the agents answered with keys.
		form := qu.Required != nil
		a := approval.AskAnswer{Form: form, Dropdown: slices.Contains(q.Dropdowns, qu.ID), Other: form && qu.AllowText, Above: qu.Header, Prompt: qu.Prompt, Multi: qu.Multi}
		for _, o := range qu.Options {
			// The whole list as the person saw it, which the screen must show.
			a.Choices = append(a.Choices, o.Label)
		}
		if len(vals) == 0 && qu.Required != nil && !*qu.Required {
			// An optional question left unanswered keeps what the dialog
			// holds (only omp's form says which are optional).
			a.Keep = true
			for _, v := range qu.Default {
				if label, ok := labelOf(qu, v); ok {
					v = label
				}
				a.Default = append(a.Default, v)
			}
			keyed = append(keyed, a)
			continue
		}
		if len(vals) == 0 {
			return nil, nil, nil, invalidArgs("answer every question")
		}
		for _, v := range vals {
			if label, ok := labelOf(qu, v); ok {
				// Its place too: two choices can read the same.
				a.Labels = append(a.Labels, label)
				a.Picks = append(a.Picks, placeOf(qu, v))
			} else if a.Text == "" && (qu.AllowText || len(qu.Options) == 0) {
				a.Text = v
			} else {
				return nil, nil, nil, invalidArgs("an answer is not one of the question's options")
			}
		}
		if !qu.Multi && len(a.Labels)+boolInt(a.Text != "") > 1 {
			return nil, nil, nil, invalidArgs("a single-choice question takes one answer")
		}
		prompts = append(prompts, qu.Prompt)
		// In the order of the questions, never by their text: two may read
		// alike once redacted, or even as asked.
		texts = append(texts, strings.Join(append(a.Labels, nonEmpty([]string{a.Text})...), ", "))
		keyed = append(keyed, a)
	}
	return keyed, prompts, texts, nil
}

// keyedResult turns a key driver's outcome into an action result: applied,
// or failed with the driver's own words.
func keyedResult(err error) (harness.ActionResult, error) {
	if err == nil {
		return harness.ActionResult{Result: harness.ResultApplied}, nil
	}
	var ae *approval.AskError
	var de *approval.DoubtError
	switch {
	case errors.As(err, &de) && errors.As(err, &ae):
		return harness.ActionResult{Result: harness.ResultFailed, Message: ae.Msg, Reason: harness.ReasonDoubt}, nil
	case errors.As(err, &de):
		return harness.ActionResult{Result: harness.ResultFailed, Message: "The answer may have reached the terminal; check it there",
			Reason: harness.ReasonDoubt}, nil
	case errors.As(err, &ae):
		return harness.ActionResult{Result: harness.ResultFailed, Message: ae.Msg}, nil
	}
	return harness.ActionResult{Result: harness.ResultFailed, Message: "The answer could not be sent"}, nil
}

// openQuestion returns the question item target while it can be answered,
// or the result to give instead.
func (e *Engine) openQuestion(ctx context.Context, s *sess, target string) (*harness.QuestionBody, harness.ActionResult, error) {
	if e.cfg.Approvals == nil {
		return nil, harness.ActionResult{Result: harness.ResultFallback}, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	it, ok := e.log.Get(s.id, target)
	it = harness.Clone(it)
	if !ok || it.Question == nil || len(it.Question.Questions) == 0 {
		return nil, harness.ActionResult{Result: harness.ResultFailed, Message: "The question is no longer open", Reason: harness.ReasonClosed}, nil
	}
	if len(it.Question.Answered) > 0 {
		return nil, harness.ActionResult{Result: harness.ResultFailed, Message: "The question was already answered", Reason: harness.ReasonAnswered}, nil
	}
	if pin := pinnedTo(ctx); pin != "" && pin != s.answerPrintLocked(it) {
		// Asked anew since the answer was pinned: the copy read here is
		// what the keys or the hook's answers are built from.
		return nil, harness.ActionResult{Result: harness.ResultFailed, Message: "The question changed", Reason: harness.ReasonChanged}, nil
	}
	return it.Question, harness.ActionResult{}, nil
}

// placeOf is choice id's place among q's choices, from one.
func placeOf(q harness.Question, id string) int {
	for i, o := range q.Options {
		if o.ID == id {
			return i + 1
		}
	}
	return 0
}

func labelOf(q harness.Question, id string) (string, bool) {
	for _, o := range q.Options {
		if o.ID == id {
			return o.Label, true
		}
	}
	return "", false
}

func nonEmpty(v []string) []string {
	var out []string
	for _, s := range v {
		if strings.TrimSpace(s) != "" {
			out = append(out, s)
		}
	}
	return out
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
