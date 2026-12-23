package store

import "context"

const (
	reasonAnsweredElsewhere = "answered_elsewhere"
	reasonTerminalOnly      = "terminal_only"
)

// PreparingAnswer marks a claim whose transport must wait for StartAnswer.
// Recovery can withdraw it only when neither the shared mark nor the
// transition to a started answer was recorded.
const PreparingAnswer = "answer-preparing"

// StartAnswer durably records that this answer may leave the helper.
// Check ownership again in the same transaction. Even a repeated call
// must still own the request and flush the record before returning.
func (s *Store) StartAnswer(ctx context.Context, effect string) error {
	if !s.recovered.Load() {
		return ErrNotRecovered
	}
	return s.write(ctx, func(tx *wtx) error {
		tx.flush = true
		n, err := tx.exec(`UPDATE effect SET mark_feed = 'answer', rev = rev + CASE WHEN mark_feed = ? THEN 1 ELSE 0 END
			WHERE id = ? AND kind = 'answer' AND state = 'claimed' AND stale = 0 AND incarnation = ?
			AND mark_feed IN (?, 'answer') AND EXISTS (SELECT 1 FROM request r
				WHERE r.id = effect.request AND r.state = 'claimed' AND r.command = effect.command
				AND r.generation = effect.generation AND r.run = effect.run)`, PreparingAnswer, effect, s.incarnation, PreparingAnswer)
		if err != nil {
			return err
		}
		if n != 1 {
			return ErrStaleRevision
		}
		return nil
	})
}

// AnswerOutcome is what the dispatcher knows after trying to answer.
type AnswerOutcome int

const (
	// AnswerAcknowledged: the waiting hook took the reply, or the agent's
	// server affirmed this very reply. The answer is applied.
	AnswerAcknowledged AnswerOutcome = iota
	// AnswerSent: the reply went out with nothing to affirm it. The
	// agent's record will say how the request ended.
	AnswerSent
	// AnswerAmbiguous: the reply may or may not have gone out.
	AnswerAmbiguous
	// AnswerNotSent: nothing went out, for the reason given. The answer is
	// withdrawn and never tried again on its own.
	AnswerNotSent
	// AnswerElsewhere: another answer, from version 1 or the desk, was
	// first, and nothing went out.
	AnswerElsewhere
)

// RecordAnswer records what came of an answer this process claimed. One
// claimed by an earlier process is left to Recover and to proof.
func (s *Store) RecordAnswer(ctx context.Context, effectID string, outcome AnswerOutcome, reason string) error {
	return s.write(ctx, func(tx *wtx) error {
		e, err := tx.effect(effectID)
		if err != nil {
			return err
		}
		if e.Kind != kindAnswer {
			return invalid("an answer outcome for another kind of work")
		}
		if e.Incarnation != s.incarnation && e.State != stateQueued {
			return nil
		}
		switch outcome {
		case AnswerAcknowledged:
			return tx.acknowledge(e)
		case AnswerAmbiguous:
			return tx.markUncertain(e.ID, reasonDeliveryUnknown)
		case AnswerNotSent:
			tx.flush = true
			if reason == "" {
				reason = reasonNotSent
			}
			if err := tx.unclaim(e); err != nil {
				return err
			}
			return tx.withdrawEffect(e.ID, reason)
		case AnswerElsewhere:
			if e.State != stateQueued && e.State != stateClaimed {
				return nil
			}
			if _, err := tx.exec(`UPDATE effect SET state = 'refused', hold = '', blocking = '', rev = rev + 1 WHERE id = ?`, e.ID); err != nil {
				return err
			}
			if err := tx.setCommand(e.Command, stateRefused, reasonAnsweredElsewhere); err != nil {
				return err
			}
			// The request is no longer ours; the record says how it ended.
			if err := tx.requestFrom(e.Request, e.Command, "claimed", "open", ""); err != nil {
				return err
			}
			return tx.refreshHolds(e.Conversation)
		}
		return nil
	})
}

// acknowledge applies an answer on its own acknowledgement: while it is in
// flight, in doubt, or settled without the record naming another choice,
// and never for a revision of the request newer than the one it answered.
func (tx *wtx) acknowledge(e effectRow) error {
	var stale bool
	var reason string
	if err := tx.row(`SELECT e.stale, c.reason FROM effect e JOIN command c ON c.id = e.command WHERE e.id = ?`, e.ID).
		Scan(&stale, &reason); err != nil {
		return err
	}
	switch {
	case stale:
		return nil
	case e.State == stateClaimed, e.State == stateUncertain:
	case e.State == stateSettled && reason != reasonClosedOtherwise:
	default:
		return nil
	}
	return tx.applyEffect(e, "ack\x00"+e.ID, "")
}

// unclaim returns an answer this process claimed to the queue, so
// withdrawEffect can take it back: nothing went out. One the store put in
// doubt meanwhile, because its request changed, is taken back too: this
// process knows it was never sent, unless a person has decided on it.
func (tx *wtx) unclaim(e effectRow) error {
	switch e.State {
	case stateClaimed:
	case stateUncertain:
		var resolution string
		if err := tx.row(`SELECT resolution FROM command WHERE id = ?`, e.Command).Scan(&resolution); err != nil || resolution != "" {
			return err
		}
	default:
		return nil
	}
	_, err := tx.exec(`UPDATE effect SET state = 'queued', incarnation = 0, claimed_at = 0, mark_feed = '', mark_identity = '',
		mark_position = 0, correlation = '', rev = rev + 1 WHERE id = ?`, e.ID)
	return err
}

// AnswerHeld reports whether an answer this process claimed still stands
// as claimed: not put in doubt, and its request not changed since.
func (s *Store) AnswerHeld(ctx context.Context, effectID string) (bool, error) {
	var held bool
	err := s.read.QueryRowContext(ctx, `SELECT state = 'claimed' AND stale = 0 AND incarnation = ? FROM effect WHERE id = ? AND kind = 'answer'`,
		s.incarnation, effectID).Scan(&held)
	return held, notFound(err)
}

// AnswerWithdrawn identifies an exact non-send persisted before a crash
// could release the matching approval. Missing rows are not evidence.
func (s *Store) AnswerWithdrawn(ctx context.Context, id string) (bool, error) {
	var withdrawn bool
	err := s.read.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM effect WHERE id=? AND kind='answer' AND state='withdrawn')`, id).Scan(&withdrawn)
	return withdrawn, err
}
