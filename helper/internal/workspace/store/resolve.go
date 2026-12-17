package store

import (
	"database/sql"
	"strconv"
)

// resolve records the person's decision on an uncertain delivery. Both
// decisions compare the receipt revision the person saw, so two devices
// cannot both decide, and neither can decide after proof has arrived.
// "arrived" is kept apart from proof: the original stays uncertain and
// carries the resolution. "send_again" is a new attempt with the original's
// frozen input, linked to it.
func (s *Store) resolve(tx *wtx, c *command, in Resolve, gate *Admission) error {
	if ok, err := tx.conversationFor(c, in.ConversationID, in.Generation); !ok {
		return err
	}
	c.Replaces = in.OriginalCommandID
	var op, state, conversation, resolution, message, request string
	var n int64
	err := tx.row(`SELECT op, state, conversation, resolution, message, request, rev FROM command WHERE id = ?`,
		in.OriginalCommandID).Scan(&op, &state, &conversation, &resolution, &message, &request, &n)
	// Only a send_again creates another prompt effect. An arrived
	// decision or refused resolution cannot itself be resolved.
	if err == nil && op == "delivery.resolve" && message != "" {
		var prompt bool
		err = tx.row(`SELECT EXISTS(SELECT 1 FROM effect WHERE command = ? AND kind = 'prompt')`, in.OriginalCommandID).Scan(&prompt)
		if prompt {
			op = "send"
		}
	}
	if err == sql.ErrNoRows || (err == nil && (conversation != in.ConversationID || (op != "send" && op != "answer"))) {
		return tx.refuse(c, reasonNotFound, "")
	}
	if err != nil {
		return err
	}
	current := strconv.FormatInt(n, 10)
	if in.Form && op != "answer" {
		return tx.refuse(c, reasonConflict, current)
	}
	switch {
	case current != in.ReceiptRev || resolution != "":
		return tx.refuse(c, reasonConflict, current)
	case state != stateUncertain:
		return tx.refuse(c, reasonNotUncertain, current)
	}
	c.Message, c.Request = message, request
	e, err := tx.commandEffect(in.OriginalCommandID)
	if err != nil {
		return err
	}
	if op == "answer" {
		if ok, err := tx.sameAnswer(e, in); !ok {
			if err != nil {
				return err
			}
			return tx.refuse(c, reasonConflict, current)
		}
		c.Run = e.Run
	}
	if in.Decision == "send_again" && op == "send" {
		if gate != nil {
			if e.Generation != in.Generation {
				return tx.refuse(c, reasonGeneration, in.Generation)
			}
			if gate.CheckPrompt != nil {
				p, err := decodePayload(e.Payload)
				if err != nil {
					return err
				}
				if reason := gate.CheckPrompt(e.Mode, p.Text, p.AttachmentIDs); reason != "" {
					return tx.refuse(c, reason, "")
				}
			}
		}
		if refused, err := tx.refuseUnoffered(c, promptAction(e.Mode)); refused || err != nil {
			return err
		}
	}
	if in.Decision == "send_again" && op == "answer" {
		// An answer may only be retried with proof that the first one was
		// not consumed, which the store cannot have.
		p, err := decodePayload(e.Payload)
		if err != nil {
			return err
		}
		if p.Typed || p.FormDigest != "" {
			return tx.refuse(c, "answer_not_retained", current)
		}
		return tx.refuse(c, reasonUnsafeRetry, current)
	}
	if in.Decision == "send_again" && e.Mode == "now" {
		if hold, err := tx.nowBlock(e.Conversation, ""); err != nil || hold != "" {
			if err != nil {
				return err
			}
			return tx.refuse(c, hold, current)
		}
	}
	// After a second attempt either one may be the one that arrives.
	if _, err := tx.exec(`UPDATE command SET resolution = ?, resolution_command = ?, rev = rev + 1,
		reason = CASE WHEN ? = 'send_again' THEN ? ELSE reason END WHERE id = ?`,
		in.Decision, c.ID, in.Decision, reasonPossibleDuplicate, in.OriginalCommandID); err != nil {
		return err
	}
	tx.touch(kindReceipt, in.OriginalCommandID)
	step("resolve.original")
	if in.Decision == "arrived" {
		c.State = stateApplied
		if err := tx.insertCommand(c); err != nil {
			return err
		}
		return tx.refreshHolds(e.Conversation)
	}
	if err := tx.insertCommand(c); err != nil {
		return err
	}
	if err := tx.setMessageState(message, stateQueued, c.ID); err != nil {
		return err
	}
	// A retry is a new effect at the same place in the queue. Only the
	// replacement can be queued, even across a reopen.
	c.effect = s.opts.NewID()
	if _, err := tx.exec(`INSERT INTO effect(id, command, conversation, generation, run, request, kind, mode, payload,
		state, seq, rev) SELECT ?, ?, conversation, generation, run, request, kind, mode, json_remove(payload, '$.proof', '$.released'), 'queued',
		seq, 1 FROM effect WHERE id = ?`, c.effect, c.ID, e.ID); err != nil {
		return err
	}
	return tx.refreshHolds(e.Conversation)
}

func (tx *wtx) commandEffect(command string) (effectRow, error) {
	var id string
	if err := tx.row(`SELECT id FROM effect WHERE command = ?`, command).Scan(&id); err != nil {
		return effectRow{}, notFound(err)
	}
	return tx.effect(id)
}

// sameAnswer checks that a resolution names the request and choice the
// original answer was for, at the request's current revision.
func (tx *wtx) sameAnswer(e effectRow, in Resolve) (bool, error) {
	if in.RequestID == "" || in.RequestID != e.Request || in.RunID != e.Run {
		return false, nil
	}
	r, err := tx.request(e.Request)
	if err != nil {
		return false, err
	}
	p, err := decodePayload(e.Payload)
	if err != nil {
		return false, err
	}
	// The same request ID can reopen as an ordinary scalar when a
	// default disappears. Its new revision cannot resolve the old claim.
	if r.Command != e.Command || r.Generation != in.Generation || r.State != stateUncertain {
		return false, nil
	}
	return strconv.FormatInt(r.Rev, 10) == in.RequestRev && in.Form == (p.FormDigest != "") && p.ChoiceID == in.ChoiceID, nil
}
