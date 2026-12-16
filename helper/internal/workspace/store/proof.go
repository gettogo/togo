package store

import (
	"database/sql"
	"strconv"
)

// proofKey names one observation in one source. Each counts once: the
// effect table holds it under a unique index.
func proofKey(r Reading, position int64) string {
	return r.Feed + "\x00" + r.Identity + "\x00" + strconv.FormatInt(position, 10)
}

func (tx *wtx) proofUsed(key string) (bool, error) {
	var used bool
	err := tx.row(`SELECT EXISTS(SELECT 1 FROM effect WHERE proof = ?)`, key).Scan(&used)
	return used, err
}

// candidates lists the in-flight effects that a piece of evidence at
// position could belong to: claimed or uncertain, of this generation, and
// claimed in the same source before that position.
func (tx *wtx) candidates(r Reading, generation string, position int64, where string, args ...any) ([]string, error) {
	args = append([]any{r.ConversationID, generation, r.Feed, r.Identity, position}, args...)
	return tx.effectIDs(`conversation = ? AND generation = ? AND state IN ('claimed', 'uncertain')
		AND mark_feed = ? AND mark_identity = ? AND mark_position < ? AND `+where, args...)
}

// proveInput settles the one prompt, or the one reply to a question, that
// this evidence fits. Evidence that fits two sends settles neither, because
// one line in a transcript cannot say which of two identical attempts it was.
func (tx *wtx) proveInput(r Reading, generation string, ev Evidence) error {
	key := proofKey(r, ev.Position)
	if used, err := tx.proofUsed(key); err != nil || used {
		return err
	}
	ids, err := tx.candidates(r, generation, ev.Position, `kind IN ('prompt', 'answer') AND correlation = ?`, ev.Correlation)
	if err != nil || len(ids) != 1 {
		return err
	}
	e, err := tx.effect(ids[0])
	if err != nil {
		return err
	}
	if ev.MessageKey != "" {
		var taken bool
		if err := tx.row(`SELECT EXISTS(SELECT 1 FROM message WHERE conversation = ? AND source_key = ?)`,
			r.ConversationID, ev.MessageKey).Scan(&taken); err != nil {
			return err
		}
		if !taken {
			// The transcript's copy of the prompt replaces ours instead of
			// appearing as a second message.
			if _, err := tx.exec(`UPDATE message SET source_key = ? WHERE id = ?`, ev.MessageKey, e.Message); err != nil {
				return err
			}
		}
	}
	return tx.applyEffect(e, key)
}

// applyEffect records proof. The message it sent is complete and the
// request it answered is answered, in the same commit. A second attempt
// nobody has claimed is withdrawn; one that may already have been typed is
// flagged as a possible duplicate and waits for its own evidence.
func (tx *wtx) applyEffect(e effectRow, key string) error {
	if _, err := tx.exec(`UPDATE effect SET state = 'applied', proof = ?, hold = '', blocking = '', rev = rev + 1 WHERE id = ?`, key, e.ID); err != nil {
		return err
	}
	if err := tx.setCommand(e.Command, stateApplied, ""); err != nil {
		return err
	}
	switch e.Kind {
	case kindPrompt:
		if err := tx.setMessageState(e.Message, "complete", e.Command); err != nil {
			return err
		}
	case kindAnswer:
		if err := tx.setRequestState(e.Request, "answered", e.Command); err != nil {
			return err
		}
	}
	step("proof.applied")
	if e.Replaces != "" {
		return nil
	}
	retries, err := tx.effectIDs(`command IN (SELECT id FROM command WHERE replaces = ?)`, e.Command)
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

// upsertRequest opens or closes a request named by its run. A closure that
// carries a choice is the evidence for an answer: it settles the one answer
// to this request with that same choice, claimed in this source before the
// closure was read. Any answer still queued is withdrawn.
func (tx *wtx) upsertRequest(r Reading, generation string, u RequestUpdate) error {
	run, err := tx.runID(r.ConversationID, u.RunNative)
	if err != nil {
		return err
	}
	var id, state string
	err = tx.row(`SELECT id, state FROM request WHERE run = ? AND native = ?`, run, u.Native).Scan(&id, &state)
	if err == sql.ErrNoRows {
		if u.State != "open" {
			return nil
		}
		action, err := encodeJSON(u.Action)
		if err != nil {
			return err
		}
		choices, err := encodeJSON(u.Choices)
		if err != nil {
			return err
		}
		id = tx.s.opts.NewID()
		if _, err := tx.exec(`INSERT INTO request(id, conversation, generation, run, native, question, action, choices,
			state, mode, expires, rev) VALUES(?,?,?,?,?,?,?,?,'open',?,?,1)`, id, r.ConversationID, generation, run,
			u.Native, u.Question, action, choices, u.ResponseMode, u.ExpiresAt); err != nil {
			return err
		}
		tx.touch(kindRequest, id)
		return nil
	}
	if err != nil {
		return err
	}
	if u.State == "open" {
		// A request the store had stopped trusting is open after all.
		if state == stateUncertain {
			var command string
			if err := tx.row(`SELECT command FROM request WHERE id = ?`, id).Scan(&command); err != nil {
				return err
			}
			if command == "" {
				return tx.setRequestState(id, "open", "")
			}
		}
		return nil
	}
	return tx.closeRequest(r, generation, id, u)
}

func (tx *wtx) closeRequest(r Reading, generation, id string, u RequestUpdate) error {
	owner := ""
	if u.State == "answered" && u.ChoiceID != "" && r.Feed != "" && u.Position > 0 {
		key := proofKey(r, u.Position) + "\x00" + id
		used, err := tx.proofUsed(key)
		if err != nil {
			return err
		}
		ids, err := tx.candidates(r, generation, u.Position, `kind = 'answer' AND request = ?`, id)
		if err != nil {
			return err
		}
		var match []effectRow
		for _, eid := range ids {
			e, err := tx.effect(eid)
			if err != nil {
				return err
			}
			if p, err := decodePayload(e.Payload); err != nil {
				return err
			} else if p.ChoiceID == u.ChoiceID {
				match = append(match, e)
			}
		}
		if !used && len(match) == 1 {
			if err := tx.applyEffect(match[0], key); err != nil {
				return err
			}
			owner = match[0].Command
		}
	}
	queued, err := tx.effectIDs(`kind = 'answer' AND request = ? AND state = 'queued'`, id)
	if err != nil {
		return err
	}
	for _, eid := range queued {
		if err := tx.withdrawEffect(eid, reasonRequestClosed); err != nil {
			return err
		}
	}
	// The request names a command only when that command's answer is proven.
	return tx.setRequestState(id, u.State, owner)
}

// upsertMessage adds a source entry, or replaces the one with the same key.
func (tx *wtx) upsertMessage(conversation string, m SourceMessage) error {
	item, err := encodeItem(m.Item)
	if err != nil {
		return err
	}
	var run, request string
	if m.RunNative != "" {
		if run, err = tx.runID(conversation, m.RunNative); err != nil && err != ErrNotFound {
			return err
		}
		if m.RequestNative != "" && run != "" {
			if err := tx.row(`SELECT id FROM request WHERE run = ? AND native = ?`, run, m.RequestNative).Scan(&request); err != nil && err != sql.ErrNoRows {
				return err
			}
		}
	}
	var at int64
	if !m.At.IsZero() {
		at = m.At.UnixMilli()
	}
	var id string
	err = tx.row(`SELECT id FROM message WHERE conversation = ? AND source_key = ?`, conversation, m.Key).Scan(&id)
	if err == sql.ErrNoRows {
		_, err = tx.addMessage(conversation, message{Author: m.Author, Body: m.Body, Item: item, Request: request,
			State: m.State, Run: run, SourceKey: m.Key, At: at})
		return err
	}
	if err != nil {
		return err
	}
	n, err := tx.exec(`UPDATE message SET body = ?, item = ?, request = ?, run = ?,
		state = CASE WHEN command <> '' THEN state ELSE ? END, rev = rev + 1
		WHERE id = ? AND (body <> ? OR item <> ? OR request <> ? OR run <> ? OR (command = '' AND state <> ?))`,
		m.Body, item, request, run, m.State, id, m.Body, item, request, run, m.State)
	if n > 0 {
		tx.touch(kindMessage, id)
	}
	return err
}
