package panelock

import (
	"context"
	"sync"
	"time"
)

// The answer lock lets one answer at a time reach a session, whichever way
// it goes: a reply to a waiting hook, a call to the agent's server or keys
// typed in its pane. The phone, the Watch, the Lock Screen and the
// workspace all take it, so two of them cannot both answer the same
// request; whoever holds it checks the request is still open before
// anything goes out. It is apart from the pane lease, so an answer never
// waits behind a prompt being typed. An answer that types takes the pane
// lease too, always after this lock, never before.

type answersKey struct{ id string }

var answerSlots sync.Map // id -> chan struct{}

// AnswerWait is the longest a caller waits for the answer lock, whatever
// its context allows: a request with no deadline (a reply from the Lock
// Screen handed on by the engine) must not wait for ever behind an answer
// that hangs. It covers a typed answer read back step by step.
var AnswerWait = 30 * time.Second

func answerSlot(id string) chan struct{} {
	v, ok := answerSlots.Load(id)
	if !ok {
		v, _ = answerSlots.LoadOrStore(id, make(chan struct{}, 1))
	}
	return v.(chan struct{})
}

// AcquireAnswers takes the answer lock of session id, waiting as long as
// ctx's request waits and at most AnswerWait, and returns a context that holds it: called again with
// that context it passes at once. ErrBusy means another answer kept it
// until the request gave up; nothing was sent.
func AcquireAnswers(ctx context.Context, id string) (context.Context, func(), error) {
	if HoldsAnswers(ctx, id) {
		return ctx, func() {}, nil
	}
	slot := answerSlot(id)
	t := time.NewTimer(AnswerWait)
	defer t.Stop()
	select {
	case slot <- struct{}{}:
	case <-ctx.Done():
		return ctx, func() {}, ErrBusy
	case <-t.C:
		return ctx, func() {}, ErrBusy
	}
	if ctx.Err() != nil {
		<-slot
		return ctx, func() {}, ErrBusy
	}
	var once sync.Once
	return context.WithValue(ctx, answersKey{id}, true), func() { once.Do(func() { <-slot }) }, nil
}

// HoldsAnswers reports whether ctx holds the answer lock of session id.
func HoldsAnswers(ctx context.Context, id string) bool {
	held, _ := ctx.Value(answersKey{id}).(bool)
	return held
}
