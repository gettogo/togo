package store

import "context"

// WithdrawPrompt competes with Claim on the same writer. Only true with
// no error promises that this stop withdrew the prompt before dispatch.
// A caller losing to a claim must consider an interrupt instead.
func (s *Store) WithdrawPrompt(ctx context.Context, effectID string) (bool, error) {
	return s.RefusePrompt(ctx, effectID, reasonNotSent)
}

// RefusePrompt is WithdrawPrompt with the reason the receipt shows.
func (s *Store) RefusePrompt(ctx context.Context, effectID, reason string) (bool, error) {
	withdrawn := false
	err := s.write(ctx, func(tx *wtx) error {
		e, err := tx.effect(effectID)
		if err != nil || e.Kind != kindPrompt || e.State != stateQueued {
			return err
		}
		if err := tx.withdrawEffect(e.ID, reason); err != nil {
			return err
		}
		tx.flush = true
		withdrawn = true
		return nil
	})
	return withdrawn && err == nil, err
}

// LeaveUnconfirmed ends the wait for a prompt in doubt. It stays uncertain,
// and a person can still say which it was, but it holds nothing back, and
// no later record is taken for it: that may be of a new prompt with the
// same words. False means it is not in doubt, or was decided.
func (s *Store) LeaveUnconfirmed(ctx context.Context, effectID string) (bool, error) {
	left := false
	err := s.write(ctx, func(tx *wtx) error {
		e, err := tx.effect(effectID)
		if err != nil || e.Kind != kindPrompt || e.State != stateUncertain {
			return err
		}
		var resolution string
		if err := tx.row(`SELECT resolution FROM command WHERE id = ?`, e.Command).Scan(&resolution); err != nil || resolution != "" {
			return err
		}
		// Until now, proof of an earlier attempt could still settle this
		// message. Retire every uncertain attempt together so none competes
		// with a new message that happens to have the same text.
		if _, err := tx.exec(`UPDATE effect SET stale = 1, rev = rev + 1
			WHERE conversation = ? AND state = 'uncertain' AND kind = 'prompt' AND stale = 0
			AND EXISTS (SELECT 1 FROM command WHERE id = effect.command AND message = ?)`,
			e.Conversation, e.Message); err != nil {
			return err
		}
		// The lane can move on without changing what the person saw.
		// A decision against the original receipt revision still stands.
		left = true
		return tx.refreshHolds(e.Conversation)
	})
	return left && err == nil, err
}

// Nothing accepted before startup reconciliation could go immediately.
// Only explicit queue entries may survive startup. Claims are handled
// separately by Recover because they may already have reached the agent.
func (tx *wtx) withdrawOldNow() error {
	if tx.s.recovered.Load() {
		return nil
	}
	// An answer is sent at once or never: one still queued was not sent.
	ids, err := tx.effectIDs(`state='queued' AND (kind IN ('prompt','stop') AND mode='now' OR kind='answer')`)
	if err != nil {
		return err
	}
	for _, id := range ids {
		if err := tx.withdrawEffect(id, reasonNotSent); err != nil {
			return err
		}
	}
	return nil
}
