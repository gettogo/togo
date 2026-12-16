package store

import (
	"database/sql"
)

const reasonRequestChanged = "request_changed"

func (tx *wtx) requestByNative(conversation, generation, runNative, native string) (string, error) {
	run, err := tx.runID(conversation, generation, runNative)
	if err != nil {
		return "", err
	}
	var id string
	err = tx.row(`SELECT id FROM request WHERE run = ? AND native = ?`, run, native).Scan(&id)
	return id, notFound(err)
}

// upsertRequest opens, changes or closes a request named by its run.
func (tx *wtx) upsertRequest(r Reading, generation string, u RequestUpdate) error {
	run, err := tx.runID(r.ConversationID, generation, u.RunNative)
	if err != nil {
		return err
	}
	action, err := encodeJSON(u.Action)
	if err != nil {
		return err
	}
	choices, err := encodeJSON(u.Choices)
	if err != nil {
		return err
	}
	var id, state, question, oldAction, oldChoices, mode, expires string
	err = tx.row(`SELECT id, state, question, action, choices, mode, expires FROM request WHERE run = ? AND native = ?`, run, u.Native).
		Scan(&id, &state, &question, &oldAction, &oldChoices, &mode, &expires)
	if err == sql.ErrNoRows {
		if u.State != "open" {
			return nil
		}
		id = tx.s.opts.NewID()
		if _, err := tx.exec(`INSERT INTO request(id, conversation, generation, run, native, question, action, choices,
			state, mode, expires, rev) VALUES(?,?,?,?,?,?,?,?,'open',?,?,1)`, id, r.ConversationID, generation, run,
			u.Native, u.Question, action, choices, u.ResponseMode, u.ExpiresAt); err != nil {
			return err
		}
		tx.touch(kindRequest, id)
		return tx.bumpConversation(r.ConversationID)
	}
	if err != nil {
		return err
	}
	if u.State != "open" {
		return tx.closeRequest(r, generation, id, u)
	}
	if state != "open" && state != "claimed" && state != stateUncertain {
		return nil
	}
	if question != u.Question || oldAction != action || oldChoices != choices || mode != u.ResponseMode || expires != u.ExpiresAt {
		return tx.changeRequest(id, u, action, choices)
	}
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

// changeRequest records a request whose question, target or choices
// changed. Its new revision makes an answer to the old one a conflict,
// and an answer not yet sent is withdrawn, since the person chose against
// something else.
func (tx *wtx) changeRequest(id string, u RequestUpdate, action, choices string) error {
	if _, err := tx.exec(`UPDATE request SET question = ?, action = ?, choices = ?, mode = ?, expires = ?, rev = rev + 1
		WHERE id = ?`, u.Question, action, choices, u.ResponseMode, u.ExpiresAt, id); err != nil {
		return err
	}
	tx.touch(kindRequest, id)
	queued, err := tx.effectIDs(`kind = 'answer' AND request = ? AND state = 'queued'`, id)
	if err != nil {
		return err
	}
	for _, eid := range queued {
		if err := tx.withdrawEffect(eid, reasonRequestChanged); err != nil {
			return err
		}
	}
	return nil
}

// closeRequest ends a request. A closure that carries a choice is the
// evidence for an answer: it settles the one answer to this request with
// that same choice, claimed in this source before the closure. An answer
// still queued is withdrawn; one already sent but not proven becomes
// uncertain rather than holding its conversation for ever. An owner once
// proven stays, whatever later readings repeat.
func (tx *wtx) closeRequest(r Reading, generation, id string, u RequestUpdate) error {
	var state, owner string
	if err := tx.row(`SELECT state, command FROM request WHERE id = ?`, id).Scan(&state, &owner); err != nil {
		return err
	}
	if state == "answered" && owner != "" {
		return nil
	}
	owner = ""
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
			if err := tx.applyEffect(match[0], key, ""); err != nil {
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
	sent, err := tx.effectIDs(`kind = 'answer' AND request = ? AND state = 'claimed'`, id)
	if err != nil {
		return err
	}
	for _, eid := range sent {
		if err := tx.markUncertain(eid, reasonDeliveryUnknown); err != nil {
			return err
		}
	}
	return tx.setRequestState(id, u.State, owner)
}

// runEnded closes what a run leaves behind: its open requests are
// cancelled and the stops sent to it are settled.
func (tx *wtx) runEnded(r Reading, generation, run, phase string) error {
	ids, err := tx.strings(`SELECT id FROM request WHERE run = ? AND state IN `+pendingRequest, run)
	if err != nil {
		return err
	}
	for _, id := range ids {
		if err := tx.closeRequest(r, generation, id, RequestUpdate{State: "cancelled"}); err != nil {
			return err
		}
	}
	return tx.settleStops(run, phase)
}

// upsertMessage adds a source entry, or replaces the one with the same key.
func (tx *wtx) upsertMessage(conversation, generation string, m SourceMessage) error {
	item, err := encodeItem(m.Item)
	if err != nil {
		return err
	}
	var run, request string
	if m.RunNative != "" {
		if run, err = tx.runID(conversation, generation, m.RunNative); err != nil && err != ErrNotFound {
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
