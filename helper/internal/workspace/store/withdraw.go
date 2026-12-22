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
