package store

import (
	"strconv"
)

// proofKey names one observation in one source of one conversation. Each
// counts once: the effect table holds it under a unique index.
func proofKey(r Reading, position int64) string {
	return r.ConversationID + "\x00" + r.Feed + "\x00" + r.Identity + "\x00" + strconv.FormatInt(position, 10)
}

func (tx *wtx) proofUsed(key string) (bool, error) {
	var used bool
	err := tx.row(`SELECT EXISTS(SELECT 1 FROM effect WHERE proof = ?)`, key).Scan(&used)
	return used, err
}

// candidates lists the in-flight effects that a piece of evidence at
// position could belong to: claimed or uncertain, of this generation,
// claimed in the same source before that position, and not answers to a
// question that has changed since.
func (tx *wtx) candidates(r Reading, generation string, position int64, where string, args ...any) ([]string, error) {
	args = append([]any{r.ConversationID, generation, r.Feed, r.Identity, position}, args...)
	return tx.effectIDs(`conversation = ? AND generation = ? AND state IN ('claimed', 'uncertain')
		AND mark_feed = ? AND mark_identity = ? AND mark_position < ? AND stale = 0 AND `+where, args...)
}

// proveInput settles the one prompt, or the one reply to a question, that
// this evidence fits. Evidence that fits two sends settles neither, because
// one line in a transcript cannot say which of two identical attempts it
// was. A reply must name its run, request and choice, and the request must
// still be held by that answer or closed without the record naming another
// choice: requests are recorded before evidence, so a closure with another
// choice in the same reading has already settled it for good.
func (tx *wtx) proveInput(r Reading, generation string, ev Evidence) error {
	key := proofKey(r, ev.Position)
	if used, err := tx.proofUsed(key); err != nil || used {
		return err
	}
	var ids []string
	var err error
	if ev.RequestNative == "" {
		ids, err = tx.candidates(r, generation, ev.Position, `kind = 'prompt' AND correlation = ?`, ev.Correlation)
	} else {
		ids, err = tx.replyCandidates(r, generation, ev)
	}
	if err != nil || len(ids) != 1 {
		return err
	}
	e, err := tx.effect(ids[0])
	if err != nil {
		return err
	}
	if ev.MessageKey != "" && e.Kind == kindPrompt {
		if err := tx.linkPrompt(e, ev.MessageKey); err != nil {
			if err == errKeyTaken {
				return tx.markUncertain(e.ID, reasonDeliveryUnknown)
			}
			return err
		}
	}
	return tx.applyEffect(e, key, "")
}

// replyCandidates are the answers a reply could acknowledge: sent to this
// request, at the revision that is still current, with the same choice. An
// answer already settled counts too, since an acknowledgement may come
// after the record closed the request, unless the record named another
// choice: an acknowledgement never overrides how the record says it ended.
func (tx *wtx) replyCandidates(r Reading, generation string, ev Evidence) ([]string, error) {
	request, err := tx.requestByNative(r.ConversationID, generation, ev.RunNative, ev.RequestNative)
	if err == ErrNotFound {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	ids, err := tx.effectIDs(`conversation = ? AND generation = ? AND mark_feed = ? AND mark_identity = ? AND mark_position < ?
		AND stale = 0 AND kind = 'answer' AND request = ? AND correlation = ? AND (state IN ('claimed', 'uncertain')
		OR state = 'settled' AND command IN (SELECT id FROM command WHERE reason <> ?))`,
		r.ConversationID, generation, r.Feed, r.Identity, ev.Position, request, ev.Correlation, reasonClosedOtherwise)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, id := range ids {
		e, err := tx.effect(id)
		if err != nil {
			return nil, err
		}
		p, err := decodePayload(e.Payload)
		if err != nil {
			return nil, err
		}
		held := e.State == stateSettled
		if !held {
			if err := tx.row(`SELECT EXISTS(SELECT 1 FROM request WHERE id = ? AND command = ? AND state IN ('claimed', 'uncertain'))`,
				request, e.Command).Scan(&held); err != nil {
				return nil, err
			}
		}
		if held && p.ChoiceID == ev.ChoiceID {
			out = append(out, id)
		}
	}
	return out, nil
}

// applyEffect records proof. The message it sent is complete and the
// request it answered is answered, in the same commit. A second attempt
// nobody has claimed is withdrawn; one that may already have been typed is
// flagged as a possible duplicate and waits for its own evidence.
func (tx *wtx) applyEffect(e effectRow, key, reason string) error {
	if _, err := tx.exec(`UPDATE effect SET state = 'applied', proof = ?, hold = '', blocking = '', rev = rev + 1 WHERE id = ?`, key, e.ID); err != nil {
		return err
	}
	if err := tx.setCommand(e.Command, stateApplied, reason); err != nil {
		return err
	}
	switch e.Kind {
	case kindPrompt:
		if err := tx.setMessageState(e.Message, "complete", e.Command); err != nil {
			return err
		}
	case kindAnswer:
		if err := tx.acknowledged(e); err != nil {
			return err
		}
	}
	step("proof.applied")
	if e.Kind != kindPrompt {
		return nil
	}
	// Follow only successful send_again links. The active attempt
	// may be several replacements ahead of the one just proven.
	// Leave intermediate receipts and their decisions intact.
	retries, err := tx.effectIDs(`command IN (
		WITH RECURSIVE attempts(id, resolution, next) AS (
			SELECT id, resolution, resolution_command FROM command WHERE id = ?
			UNION ALL
			SELECT c.id, c.resolution, c.resolution_command FROM attempts a JOIN command c ON c.id = a.next
			WHERE a.resolution = 'send_again'
		)
		SELECT id FROM attempts WHERE resolution = '' AND id <> ?
	)`, e.Command, e.Command)
	if err != nil {
		return err
	}
	for _, id := range retries {
		retry, err := tx.effect(id)
		if err != nil {
			return err
		}
		switch retry.State {
		case stateQueued:
			if err := tx.withdrawEffect(id, reasonOriginalApplied); err != nil {
				return err
			}
		case stateClaimed, stateUncertain:
			if err := tx.setCommand(retry.Command, stateUncertain, reasonPossibleDuplicate); err != nil {
				return err
			}
		}
	}
	return nil
}

// acknowledged records on the request that this answer closed it, with the
// choice the acknowledgement names. A request that expired or was cancelled
// stays so; a decision the record gave is kept.
func (tx *wtx) acknowledged(e effectRow) error {
	p, err := decodePayload(e.Payload)
	if err != nil {
		return err
	}
	n, err := tx.exec(`UPDATE request SET state = 'answered', command = ?, decision = CASE WHEN decision = '' THEN 'answered' ELSE decision END,
		choice = ?, rev = rev + 1 WHERE id = ? AND state IN ('open', 'claimed', 'uncertain', 'answered')`, e.Command, p.ChoiceID, e.Request)
	if err != nil || n == 0 {
		return err
	}
	if err := tx.requestChanged(e.Request); err != nil {
		return err
	}
	return tx.endMadeUpRun(e.Request)
}

// settleStops runs when a run ends. A stop sent to it has done what it
// asked: the run no longer runs. If the run ended some other way the stop
// is still settled, with that said, so it never blocks the conversation.
// A stop not yet sent is withdrawn.
func (tx *wtx) settleStops(run, phase string) error {
	reason := ""
	if phase != "stopped" {
		reason = reasonRunEnded
	}
	ids, err := tx.effectIDs(`kind = 'stop' AND run = ? AND state IN ('claimed', 'uncertain')`, run)
	if err != nil {
		return err
	}
	for _, id := range ids {
		e, err := tx.effect(id)
		if err != nil {
			return err
		}
		if err := tx.applyEffect(e, "run-ended\x00"+id, reason); err != nil {
			return err
		}
	}
	queued, err := tx.effectIDs(`kind = 'stop' AND run = ? AND state = 'queued'`, run)
	if err != nil {
		return err
	}
	for _, id := range queued {
		if err := tx.withdrawEffect(id, reasonRunEnded); err != nil {
			return err
		}
	}
	return nil
}

// settleStarts runs when a conversation is seen online. The agent appearing
// under the generation a start created proves that start.
func (tx *wtx) settleStarts(conversation, generation string) error {
	ids, err := tx.effectIDs(`kind = 'start' AND conversation = ? AND generation = ? AND state IN ('claimed', 'uncertain')`,
		conversation, generation)
	if err != nil {
		return err
	}
	for _, id := range ids {
		e, err := tx.effect(id)
		if err != nil {
			return err
		}
		if err := tx.applyEffect(e, "started\x00"+id, ""); err != nil {
			return err
		}
	}
	return nil
}
