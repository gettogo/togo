package engine

import (
	"context"
	"errors"

	"github.com/gettogo/togo/helper/internal/approval"
	"github.com/gettogo/togo/helper/internal/harness"
)

func rejectedHandoff(err error) harness.ActionResult {
	reason := harness.ReasonNotSent
	var doubt *approval.DoubtError
	if errors.As(err, &doubt) {
		reason = harness.ReasonDoubt
	}
	return harness.ActionResult{Result: harness.ResultFailed, Reason: reason, Message: err.Error()}
}

// A hook can read a reply, or a connection can accept the write, before
// the agent records what happened. Only a known non-send releases the
// mark here. The record releases it even if another helper reads it.
func (e *Engine) beginHandoff(ctx context.Context, id string) (func(), error) {
	if store, ok := e.cfg.Approvals.(interface {
		BeginHandoff(context.Context, string) (func(), error)
	}); ok {
		return store.BeginHandoff(ctx, id)
	}
	return func() {}, nil
}

func (e *Engine) handToHook(ctx context.Context, hook questionHookFor, session, target string, prompts, texts []string) (waiting, taken, other bool, err error) {
	if h, ok := hook.(interface{ QuestionWaiting(string) bool }); ok && !h.QuestionWaiting(session) {
		return false, false, false, nil
	}
	release, err := e.beginHandoff(ctx, session)
	if err != nil {
		return false, false, false, err
	}
	waiting, taken, other = hook.AnswerQuestionFor(session, target, prompts, texts, withoutKeys(ctx))
	if !waiting {
		release()
	}
	return waiting, taken, other, nil
}
