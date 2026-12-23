package enginetest

import (
	"context"

	"github.com/gettogo/togo/helper/internal/approval"
	"github.com/gettogo/togo/helper/internal/wire"
)

// approvals is the engine's view of the store; it follows the store a
// restart builds.
type approvals struct{ r *Rig }

func (a approvals) store() *approval.Store {
	a.r.mu.Lock()
	defer a.r.mu.Unlock()
	return a.r.Approvals
}

func (a approvals) Pending(id string) []wire.Approval {
	if s := a.store(); s != nil {
		return s.Pending(id)
	}
	return nil
}

func (a approvals) Answer(ctx context.Context, requestID, raw, by string) error {
	return a.store().Answer(ctx, requestID, raw, by)
}

func (a approvals) OpenAsk(ctx context.Context, p wire.AskParams) (wire.Approval, <-chan string) {
	ap, ch := a.store().OpenAsk(ctx, p)
	a.r.waitAskGate()
	return ap, ch
}

func (a approvals) CloseDesk(requestID string)  { a.store().CloseDesk(requestID) }
func (a approvals) ClosePhone(requestID string) { a.store().ClosePhone(requestID) }
func (a approvals) KeepOpen(requestID string, still func() bool) {
	a.store().KeepOpen(requestID, still)
}

// The ways the store answers a question with the pane's keys or a waiting
// hook (the engine finds them by interface).

func (a approvals) AnswerChoice(ctx context.Context, sessionID string, answers []approval.AskAnswer) error {
	return a.store().AnswerChoice(ctx, sessionID, answers)
}

func (a approvals) AnswerChoiceOpen(ctx context.Context, sessionID string, answers []approval.AskAnswer, open func() bool) error {
	return a.store().AnswerChoiceOpen(ctx, sessionID, answers, open)
}

// ShellCalls takes the open calls of the agent's record, which say where a
// command on screen runs.
func (a approvals) ShellCalls(sessionID string, calls []wire.ShellCall) {
	if s := a.store(); s != nil {
		s.ShellCalls(sessionID, calls)
	}
}

func (a approvals) QuestionInDoubt(sessionID, print string) bool {
	return a.store().QuestionInDoubt(sessionID, print)
}

func (a approvals) QuestionClosed(sessionID, print string) {
	a.store().QuestionClosed(sessionID, print)
}

func (a approvals) BeginHTTPAnswer(ctx context.Context, session, scope string) (func(), error) {
	return a.store().BeginHTTPAnswer(ctx, session, scope)
}

func (a approvals) ReconcileHTTPAnswers(session, scope string, pending []string) {
	a.store().ReconcileHTTPAnswers(session, scope, pending)
}

func (a approvals) AnswerAsk(ctx context.Context, sessionID string, answers []approval.AskAnswer) error {
	return a.store().AnswerAsk(ctx, sessionID, answers)
}

func (a approvals) AnswerQuestion(sessionID string, prompts []string, answers map[string]string) bool {
	return a.store().AnswerQuestion(sessionID, prompts, answers)
}
