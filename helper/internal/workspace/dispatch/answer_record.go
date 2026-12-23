package dispatch

import (
	"context"
	"time"

	"github.com/gettogo/togo/helper/internal/approval"
	"github.com/gettogo/togo/helper/internal/workspace/store"
)

func (s *Service) sendClaimed(ctx, locked context.Context, t target, w store.Work, apr Approvals, eng Answerer) error {
	start := func() error {
		if s.beforeStart != nil {
			s.beforeStart()
		}
		write, cancel := context.WithTimeout(context.WithoutCancel(locked), 3*time.Second)
		defer cancel()
		return s.db.StartAnswer(write, w.EffectID)
	}
	if t.approval && !t.typed {
		// A standalone ask has no screen or agent question. Its reply
		// goes directly to a waiting caller, which dies with the helper.
		if err := start(); err != nil {
			return s.record(ctx, w.EffectID, store.AnswerNotSent, requestChanged)
		}
	}
	sending, complete := approval.WithAnswerClaim(locked, w.EffectID, start)
	outcome, why := send(sending, t, w, apr, eng)
	if (outcome == store.AnswerAcknowledged || outcome == store.AnswerSent) && t.linked != "" {
		// The Lock Screen's copy of the question: answered from here, so
		// a late answer there learns that it lost.
		apr.ClosePhone(t.linked)
	}
	err := s.record(ctx, w.EffectID, outcome, why)
	if s.afterRecord != nil {
		s.afterRecord()
	}
	complete(err == nil)
	return err
}

// record writes what came of an answer. Its time starts here, not before
// the call: an acknowledgement that took long must still be written, even
// when the client that sent the command has gone.
func (s *Service) record(ctx context.Context, effect string, outcome store.AnswerOutcome, why string) error {
	finish, done := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer done()
	return s.db.RecordAnswer(finish, effect, outcome, why)
}
