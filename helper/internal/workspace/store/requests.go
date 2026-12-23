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
	u = u.asOffered()
	action, err := encodeJSON(u.Action)
	if err != nil {
		return err
	}
	choices, err := encodeJSON(u.Choices)
	if err != nil {
		return err
	}
	picks, err := encodePicks(u.Picks)
	if err != nil {
		return err
	}
	var form string
	if u.Form != nil {
		if form, err = encodeJSON(u.Form); err != nil {
			return err
		}
	}
	if u.MovedFrom != "" {
		moved, err := tx.moveRequest(r, generation, run, u)
		if err != nil || moved {
			return err
		}
	}
	var id, state, question, oldAction, oldChoices, oldForm, mode, expires, occurrence, unanswerable, oldPicks string
	err = tx.row(`SELECT id, state, question, action, choices, form, mode, expires, occurrence, unanswerable, picks FROM request WHERE run = ? AND native = ?`, run, u.Native).
		Scan(&id, &state, &question, &oldAction, &oldChoices, &oldForm, &mode, &expires, &occurrence, &unanswerable, &oldPicks)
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
		session, start, err := tx.ownerOf("request", r.ConversationID, u.Native, u.Occurrence, u.Session, u.Start)
		if err != nil {
			return err
		}
		if _, err := tx.exec(`INSERT INTO request(id, conversation, generation, run, native, question, action, choices,
			form, state, mode, expires, occurrence, session, start, unanswerable, picks, rev) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,1)`, id, r.ConversationID,
			generation, run, u.Native, u.Question, action, choices, form, state, u.ResponseMode, u.ExpiresAt, u.Occurrence,
			session, start, u.Unanswerable, picks); err != nil {
			return err
		}
		tx.touch(kindRequest, id)
		return tx.bumpConversation(r.ConversationID)
	}
	if err != nil {
		return err
	}
	if u.Occurrence != occurrence {
		if u.State != "open" || u.Occurrence == "" || runEnded != 0 && !slices.Contains(tx.ending, run) {
			return nil
		}
		return tx.newOccurrence(id, occurrence, u, action, choices, form)
	}
	if u.State != "open" {
		return tx.closeRequest(r, generation, id, u)
	}
	if state != "open" && state != "claimed" && state != stateUncertain {
		return nil
	}
	if u.nothingLeft() && question == u.Question && oldAction == action {
		choices = oldChoices
	}
	if question != u.Question || oldAction != action || choices != oldChoices && !u.sameChoices(oldChoices) || oldForm != form || expires != u.ExpiresAt {
		return tx.changeRequest(id, u, action, choices, form)
	}
	if mode != u.ResponseMode || oldChoices != choices || oldPicks != picks {
		// A hook can stop waiting as it takes a reply, a dialog can be
		// unreadable while keys go into it, and a newer helper can say more
		// of the choices. Change the offer, but keep the same claim and its
		// evidence, also one in doubt since before a restart. A queued
		// answer still has to withdraw.
		if mode != "message" && u.ResponseMode != "message" {
			n, err := tx.exec(`UPDATE request SET mode=?, unanswerable=?, choices=?, picks=?, rev=rev+1 WHERE id=? AND state IN ('claimed','uncertain')
                AND EXISTS (SELECT 1 FROM effect e WHERE e.request=request.id AND e.command=request.command
                AND e.kind='answer' AND e.stale=0 AND e.state IN ('claimed','uncertain'))`, u.ResponseMode, u.Unanswerable, choices, picks, id)
			if err != nil {
				return err
			}
			if n != 0 {
				return tx.requestChanged(id)
			}
		}
		return tx.changeRequest(id, u, action, choices, form)
	}
	if unanswerable != u.Unanswerable {
		// The question stands; only what is said beside it changed. An
		// answer on its way is not taken back for that.
		if _, err := tx.exec(`UPDATE request SET unanswerable=?, rev=rev+1 WHERE id=?`, u.Unanswerable, id); err != nil {
			return err
		}
		if err := tx.requestChanged(id); err != nil {
			return err
		}
	}
	// A request the store had stopped trusting is open after all.
	_, err = tx.reopenUntouched(id)
	return err
}

// reopenUntouched opens a request the store had stopped trusting when no
// answer to it is in doubt.
func (tx *wtx) reopenUntouched(id string) (bool, error) {
	var state, command string
	if err := tx.row(`SELECT state, command FROM request WHERE id = ?`, id).Scan(&state, &command); err != nil {
		return false, err
	}
	if state != stateUncertain || command != "" {
		return false, nil
	}
	return true, tx.setRequestState(id, "open", "")
}

// changeRequest records a request whose question, target or choices
// changed. Its new revision makes an answer to the old one a conflict. An
// answer not yet sent is withdrawn, since the person chose against
// something else; one already sent may have reached the old question, so
// it becomes uncertain and is marked stale: no later choice, even an equal
// one, can prove it against the new question. The request is open again
// for a new answer.
func (tx *wtx) changeRequest(id string, u RequestUpdate, action, choices, form string) error {
	picks, err := encodePicks(u.Picks)
	if err != nil {
		return err
	}
	if _, err := tx.exec(`UPDATE request SET question = ?, action = ?, choices = ?, form = ?, mode = ?, expires = ?, unanswerable = ?, picks = ?, rev = rev + 1
		WHERE id = ?`, u.Question, action, choices, form, u.ResponseMode, u.ExpiresAt, u.Unanswerable, picks, id); err != nil {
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
	sent, err := tx.effectIDs(`kind = 'answer' AND request = ? AND stale = 0 AND state IN ('claimed', 'uncertain')`, id)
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
		// One a restore stopped trusting, with no answer of its own, is
		// open after all: its source just said so.
		if reopened, err := tx.reopenUntouched(id); err != nil || reopened {
			return err
		}
		return tx.requestChanged(id)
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
	// Only a complete observation can distinguish matching and different answers.
	if !row.acceptsForm(u.Answers) {
		u.Answers = nil
	}
	if row.Form != "" {
		u.ChoiceID = row.observedPick(u.Answers)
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
	if u.State == "answered" && row.Form != "" {
		if u.Decision == "answered" || u.Answers != nil {
			decision, choice = "answered", u.ChoiceID
		}
	} else if u.State == "answered" {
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
	case stale || u.State != "answered" || p.HookProofOnly:
	case p.FormDigest != "":
		if u.Answers != nil {
			reason = reasonClosedOtherwise
			if matchesDigest(p.FormDigest, formHash(*u.Answers)) {
				reason = reasonClosedAsSent
			}
		}
	case u.ChoiceID == "" || p.Typed && u.ChoiceID == p.ChoiceID:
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
	item, err := encodeItem(withoutAnswerText(m.Item))
	if err != nil {
		return err
	}
	var run, request string
	if m.RunNative != "" {
		if run, err = tx.runID(conversation, generation, m.RunNative); err != nil && err != ErrNotFound {
			return err
		}
		if m.RequestNative != "" && run != "" {
			var occurrence string
			if err := tx.row(`SELECT id,occurrence FROM request WHERE run = ? AND native = ?`, run, m.RequestNative).Scan(&request, &occurrence); err != nil && err != sql.ErrNoRows {
				return err
			}
			if occurrence != "" && m.Item != nil && m.Item.Question != nil && occurrence != m.Item.Question.Occurrence {
				// A late copy must not change the newer ask's timestamp.
				return nil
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
	u.MovedFrom, u.State = "", "open"
	return true, tx.upsertRequest(r, generation, u)
}
