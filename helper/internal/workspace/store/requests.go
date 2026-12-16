package store

import (
	"database/sql"
	"slices"
)

const reasonRequestChanged = "request_changed"

func (tx *wtx) requestByNative(conversation, generation, runNative, native string) (string, error) {
	run, err := tx.runID(conversation, generation, runNative)
	if err != nil {
		return "", err
	}
	if to, ok := tx.movedTo[run+"\x00"+native]; ok {
		run = to
	}
	var id string
	err = tx.row(`SELECT id FROM request WHERE run = ? AND native = ?`, run, native).Scan(&id)
	return id, notFound(err)
}

// upsertRequest opens, changes or closes a request named by its run.
func (tx *wtx) upsertRequest(r Reading, generation string, u RequestUpdate) error {
	run, err := tx.runID(r.ConversationID, generation, u.RunNative)
	if err == ErrNotFound {
		// A run this generation never reported, or one of an earlier
		// generation: no request of it can be answered now.
		return nil
	}
	if err != nil {
		return err
	}
	if to, ok := tx.movedTo[run+"\x00"+u.Native]; ok && u.MovedFrom == "" {
		run = to
	}
	var runEnded int64
	if err := tx.row(`SELECT ended_at FROM run WHERE id = ?`, run).Scan(&runEnded); err != nil {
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
	if u.MovedFrom != "" {
		moved, err := tx.moveRequest(r, generation, run, u)
		if err != nil || moved {
			return err
		}
	}
	var id, state, question, oldAction, oldChoices, mode, expires string
	err = tx.row(`SELECT id, state, question, action, choices, mode, expires FROM request WHERE run = ? AND native = ?`, run, u.Native).
		Scan(&id, &state, &question, &oldAction, &oldChoices, &mode, &expires)
	if err == sql.ErrNoRows {
		if u.State != "open" {
			return nil
		}
		// If this reading ends the run, its own closures take precedence:
		// runEnded cancels anything left open before commit. A run that
		// ended earlier has already had that cleanup.
		state := "open"
		if runEnded != 0 && !slices.Contains(tx.ending, run) {
			state = "cancelled"
		}
		id = tx.s.opts.NewID()
		if _, err := tx.exec(`INSERT INTO request(id, conversation, generation, run, native, question, action, choices,
			state, mode, expires, rev) VALUES(?,?,?,?,?,?,?,?,?,?,?,1)`, id, r.ConversationID, generation, run,
			u.Native, u.Question, action, choices, state, u.ResponseMode, u.ExpiresAt); err != nil {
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
// changed. Its new revision makes an answer to the old one a conflict. An
// answer not yet sent is withdrawn, since the person chose against
// something else; one already sent may have reached the old question, so
// it becomes uncertain and is marked stale: no later choice, even an equal
// one, can prove it against the new question. The request is open again
// for a new answer.
func (tx *wtx) changeRequest(id string, u RequestUpdate, action, choices string) error {
	if _, err := tx.exec(`UPDATE request SET question = ?, action = ?, choices = ?, mode = ?, expires = ?, rev = rev + 1
		WHERE id = ?`, u.Question, action, choices, u.ResponseMode, u.ExpiresAt, id); err != nil {
		return err
	}
	return tx.requestRenewed(id)
}

// requestRenewed takes back what was answered to a request before it
// changed or was asked again: an answer not sent yet is withdrawn, one
// already sent becomes uncertain and stale, and the request is open again.
func (tx *wtx) requestRenewed(id string) error {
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
	sent, err := tx.effectIDs(`kind = 'answer' AND request = ? AND state IN ('claimed', 'uncertain')`, id)
	if err != nil {
		return err
	}
	for _, eid := range sent {
		if err := tx.markUncertain(eid, reasonDeliveryUnknown); err != nil {
			return err
		}
		if _, err := tx.exec(`UPDATE effect SET stale = 1 WHERE id = ?`, eid); err != nil {
			return err
		}
	}
	if len(sent) == 0 {
		return nil
	}
	return tx.setRequestState(id, "open", "")
}

// closeRequest ends a request when a source that knows says it is closed.
// The closure is about the request, never about who answered it: an
// answer sent to it settles, closed as sent when the record names the
// choice it sent, otherwise when the record names another, and unknown
// when the record names none, the request expired or was cancelled, or
// the answer went to an older revision. Only an acknowledgement of the
// answer itself makes it applied. An answer still queued is withdrawn. A
// request already closed keeps its state and how it ended.
func (tx *wtx) closeRequest(r Reading, generation, id string, u RequestUpdate) error {
	row, err := tx.request(id)
	if err != nil {
		return err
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
	sent, err := tx.effectIDs(`kind = 'answer' AND request = ? AND state IN ('claimed', 'uncertain')`, id)
	if err != nil {
		return err
	}
	for _, eid := range sent {
		if err := tx.settleAnswer(eid, u); err != nil {
			return err
		}
	}
	if row.State == "answered" || row.State == "cancelled" || row.State == "expired" {
		return nil
	}
	decision, choice := "", ""
	if u.State == "answered" {
		decision = u.Decision
		if u.ChoiceID != "" && row.hasChoice(u.ChoiceID) {
			choice = u.ChoiceID
		}
		if decision == "" && choice != "" {
			// The record names a choice but not what it means.
			decision = "answered"
		}
	}
	if _, err := tx.exec(`UPDATE request SET state = ?, command = '', decision = ?, choice = ?, rev = rev + 1 WHERE id = ?`,
		u.State, decision, choice, id); err != nil {
		return err
	}
	return tx.requestChanged(id)
}

// settleAnswer ends an answer that was sent to a request now closed.
func (tx *wtx) settleAnswer(id string, u RequestUpdate) error {
	e, err := tx.effect(id)
	if err != nil {
		return err
	}
	var stale bool
	if err := tx.row(`SELECT stale FROM effect WHERE id = ?`, id).Scan(&stale); err != nil {
		return err
	}
	p, err := decodePayload(e.Payload)
	if err != nil {
		return err
	}
	reason := reasonClosedUnknown
	switch {
	case stale || u.State != "answered" || u.ChoiceID == "":
	case u.ChoiceID == p.ChoiceID:
		reason = reasonClosedAsSent
	default:
		reason = reasonClosedOtherwise
	}
	if _, err := tx.exec(`UPDATE effect SET state = 'settled', hold = '', blocking = '', rev = rev + 1 WHERE id = ?`, id); err != nil {
		return err
	}
	return tx.setCommand(e.Command, stateSettled, reason)
}

// runEnded closes what a run leaves behind: its open requests are
// cancelled and the stops sent to it are settled.
func (tx *wtx) runEnded(r Reading, generation, run string) error {
	var phase string
	if err := tx.row(`SELECT phase FROM run WHERE id = ?`, run).Scan(&phase); err != nil {
		return err
	}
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
	var firstProjection, fromPhone bool
	err = tx.row(`SELECT id, command <> '' AND item = '', command <> '' FROM message WHERE conversation = ? AND source_key = ?`, conversation, m.Key).Scan(&id, &firstProjection, &fromPhone)
	if err == sql.ErrNoRows && m.Author == "user" && m.Item != nil && m.Item.User != nil && m.Item.ID != "" && m.Item.ID != m.Key {
		// The terminal mapper can arrive before the proof reader. Reuse
		// the actual phone item, without settling the command or matching
		// another prompt by text. Ordinary desk messages have no alias.
		n, linkErr := tx.exec(`UPDATE message SET source_key=? WHERE id=? AND conversation=?
			AND source_key IS NULL AND author='user' AND command IN
			(SELECT command FROM effect WHERE conversation=? AND generation=? AND kind='prompt'
			 AND state IN ('claimed','uncertain','applied'))`, m.Key, m.Item.ID, conversation, conversation, generation)
		if linkErr != nil {
			return linkErr
		}
		if n == 1 {
			id, err, firstProjection, fromPhone = m.Item.ID, nil, true, true
			step("projection.linked")
		}
	}
	if err == sql.ErrNoRows {
		_, err = tx.addMessage(conversation, message{Author: m.Author, Body: m.Body, Item: item, Request: request,
			State: m.State, Run: run, SourceKey: m.Key, At: at})
		return err
	}
	if err != nil {
		return err
	}
	if fromPhone && m.Author == "user" {
		item, err = tx.phoneSpelling(id, item)
		if err != nil {
			return err
		}
	}
	// The command reserved a row when queued. Only its first transcript
	// item knows the actual order, whether proof or the mapper came first.
	if firstProjection && m.Author == "user" && m.Item != nil && m.Item.User != nil {
		pos, err := tx.nextPosition(conversation, id, at)
		if err != nil {
			return err
		}
		if _, err = tx.exec(`UPDATE message SET position=?,at=CASE WHEN ?=0 THEN at ELSE ? END WHERE id=?`, pos, at, at, id); err != nil {
			return err
		}
	}
	if err := tx.askedAgain(id, request, item); err != nil {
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

// moveRequest moves a request that is still open from the run it was
// asked in to another run of the conversation, keeping its id. Its
// revision changes, so an answer to the old revision is a conflict; an
// answer not yet sent is withdrawn as changed, and one already sent
// follows it, still proven only by this request and its choice. It
// reports false when there is nothing open to move.
func (tx *wtx) moveRequest(r Reading, generation, run string, u RequestUpdate) (bool, error) {
	from, err := tx.runID(r.ConversationID, generation, u.MovedFrom)
	if err == ErrNotFound {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	var id string
	err = tx.row(`SELECT id FROM request WHERE run = ? AND native = ? AND state IN `+pendingRequest, from, u.Native).Scan(&id)
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	var taken bool
	if err := tx.row(`SELECT EXISTS(SELECT 1 FROM request WHERE run = ? AND native = ?)`, run, u.Native).Scan(&taken); err != nil || taken {
		return false, err
	}
	if _, err := tx.exec(`UPDATE request SET run = ?, rev = rev + 1 WHERE id = ?`, run, id); err != nil {
		return false, err
	}
	if tx.movedTo == nil {
		tx.movedTo = map[string]string{}
	}
	tx.movedTo[from+"\x00"+u.Native] = run
	step("move.request")
	queued, err := tx.effectIDs(`kind = 'answer' AND request = ? AND state = 'queued'`, id)
	if err != nil {
		return false, err
	}
	for _, eid := range queued {
		if err := tx.withdrawEffect(eid, reasonRequestChanged); err != nil {
			return false, err
		}
	}
	commands, err := tx.strings(`SELECT command FROM effect WHERE kind = 'answer' AND request = ? AND state IN ('claimed', 'uncertain')`, id)
	if err != nil {
		return false, err
	}
	if _, err := tx.exec(`UPDATE effect SET run = ? WHERE kind = 'answer' AND request = ? AND state IN ('claimed', 'uncertain')`, run, id); err != nil {
		return false, err
	}
	for _, c := range commands {
		if _, err := tx.exec(`UPDATE command SET run = ?, rev = rev + 1 WHERE id = ?`, run, c); err != nil {
			return false, err
		}
		tx.touch(kindReceipt, c)
	}
	if err := tx.requestChanged(id); err != nil {
		return false, err
	}
	// The question itself may have changed in the same update.
	return true, tx.upsertRequest(r, generation, RequestUpdate{RunNative: u.RunNative, Native: u.Native, Question: u.Question,
		ResponseMode: u.ResponseMode, ExpiresAt: u.ExpiresAt, Action: u.Action, Choices: u.Choices, State: "open"})
}

// askedAgain gives a request a new revision when its message's item says
// it was asked at another time than before: the same question asked again
// under the same id, as Codex numbers its requests afresh in a new
// app-server, is another ask, and an answer to the earlier one must not
// count for it.
func (tx *wtx) askedAgain(message, request, item string) error {
	if request == "" || item == "" {
		return nil
	}
	var was, now string
	if err := tx.row(`SELECT COALESCE(json_extract(item, '$.at'), ''), COALESCE(json_extract(?, '$.at'), '') FROM message
		WHERE id = ? AND request = ? AND item <> ''`, item, message, request).Scan(&was, &now); err != nil {
		if err == sql.ErrNoRows {
			return nil
		}
		return err
	}
	if was == "" || now == "" || was == now {
		return nil
	}
	n, err := tx.exec(`UPDATE request SET rev = rev + 1 WHERE id = ? AND state IN `+pendingRequest, request)
	if err != nil || n == 0 {
		return err
	}
	return tx.requestRenewed(request)
}
