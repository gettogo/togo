package store

import "database/sql"

// Reasons a receipt carries. Refusal reasons say which check failed and
// never echo the input.
const (
	reasonDeliveryUnknown   = "delivery_unknown"
	reasonInputUnavailable  = "input_unavailable"
	reasonPossibleDuplicate = "possible_duplicate"
	reasonOriginalApplied   = "original_applied"
	reasonConflict          = "conflict"
	reasonAlreadyClaimed    = "already_claimed"
	// An earlier answer may have reached the request, which is still
	// open: it is in doubt until a person resolves that answer.
	reasonAnswerUncertain = "answer_uncertain"
	reasonNotFound        = "not_found"
	reasonGeneration      = "generation_changed"
	reasonRequestClosed   = "request_closed"
	reasonRequestPending  = "request_pending"
	reasonBusy            = "busy"
	reasonRunEnded        = "run_ended"
	reasonEmpty           = "empty"
	reasonUnknownChoice   = "unknown_choice"
	reasonNotUncertain    = "not_uncertain"
	reasonUnsafeRetry     = "unsafe_retry"
	reasonNotSent         = "not_sent"
	// A settled answer: its request is closed, nothing ties the closure to it.
	reasonClosedAsSent    = "closed_as_sent"
	reasonClosedOtherwise = "closed_otherwise"
	reasonClosedUnknown   = "closed_unknown"
)

// Effect and receipt states. An effect is the store's own record of one
// thing to type or call; its command's receipt is what clients see.
const (
	stateQueued    = "queued"
	stateClaimed   = "claimed"
	stateApplied   = "applied"
	stateUncertain = "uncertain"
	stateWithdrawn = "withdrawn"
	stateAccepted  = "accepted"
	stateRefused   = "refused"
	// A settled command was submitted without proof of intake, or its
	// request closed without proof that this answer closed it.
	stateSettled = "settled"
)

// Request states. Open, claimed and uncertain requests are pending: a
// prompt typed while one is pending could become its answer.
const pendingRequest = `('open', 'claimed', 'uncertain')`

func (tx *wtx) strings(query string, args ...any) ([]string, error) {
	rows, err := tx.QueryContext(tx.ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func (tx *wtx) effectIDs(where string, args ...any) ([]string, error) {
	return tx.strings(`SELECT id FROM effect WHERE `+where+` ORDER BY seq`, args...)
}

func (tx *wtx) setCommand(id, state, reason string) error {
	if _, err := tx.exec(`UPDATE command SET state = ?, reason = ?, rev = rev + 1 WHERE id = ?`, state, reason, id); err != nil {
		return err
	}
	tx.touch(kindReceipt, id)
	return nil
}

func (tx *wtx) bumpReceipt(id string) error {
	if _, err := tx.exec(`UPDATE command SET rev = rev + 1 WHERE id = ?`, id); err != nil {
		return err
	}
	tx.touch(kindReceipt, id)
	return nil
}

func (tx *wtx) setMessageState(id, state, command string) error {
	if id == "" {
		return nil
	}
	n, err := tx.exec(`UPDATE message SET state = ?, command = ?, rev = rev + 1
		WHERE id = ? AND (state <> ? OR command <> ?)`, state, command, id, state, command)
	if n > 0 {
		tx.touch(kindMessage, id)
	}
	return err
}

func (tx *wtx) setRequestState(id, state, command string) error {
	n, err := tx.exec(`UPDATE request SET state = ?, command = ?, rev = rev + 1
		WHERE id = ? AND (state <> ? OR command <> ?)`, state, command, id, state, command)
	if err != nil || n == 0 {
		return err
	}
	return tx.requestChanged(id)
}

func (tx *wtx) requestChanged(id string) error {
	tx.touch(kindRequest, id)
	var conversation string
	if err := tx.row(`SELECT conversation FROM request WHERE id = ?`, id).Scan(&conversation); err != nil {
		return err
	}
	return tx.bumpConversation(conversation)
}

type effectRow struct {
	ID, Command, Conversation, Generation, Run, Request, Kind, Mode, Payload, State string
	Hold, Blocking, MarkFeed, MarkIdentity, Correlation                             string
	Seq, Incarnation, MarkPosition, Rev                                             int64
	Message, Replaces                                                               string
}

const effectCols = `e.id, e.command, e.conversation, e.generation, e.run, e.request, e.kind, e.mode, e.payload,
	e.state, e.hold, e.blocking, e.mark_feed, e.mark_identity, e.correlation, e.seq, e.incarnation,
	e.mark_position, e.rev, c.message, c.replaces`

func scanEffect(row interface{ Scan(...any) error }) (effectRow, error) {
	var e effectRow
	err := row.Scan(&e.ID, &e.Command, &e.Conversation, &e.Generation, &e.Run, &e.Request, &e.Kind, &e.Mode,
		&e.Payload, &e.State, &e.Hold, &e.Blocking, &e.MarkFeed, &e.MarkIdentity, &e.Correlation, &e.Seq,
		&e.Incarnation, &e.MarkPosition, &e.Rev, &e.Message, &e.Replaces)
	return e, err
}

func (tx *wtx) effect(id string) (effectRow, error) {
	e, err := scanEffect(tx.row(`SELECT `+effectCols+` FROM effect e JOIN command c ON c.id = e.command WHERE e.id = ?`, id))
	if err == sql.ErrNoRows {
		return e, ErrNotFound
	}
	return e, err
}

// withdrawEffect takes back work that was never claimed. Nothing was typed,
// so a message it would have sent is marked withdrawn and a request it
// claimed is open again.
func (tx *wtx) withdrawEffect(id, reason string) error {
	e, err := tx.effect(id)
	if err != nil || e.State != stateQueued {
		return err
	}
	if _, err := tx.exec(`UPDATE effect SET state = 'withdrawn', hold = '', blocking = '', rev = rev + 1 WHERE id = ?`, id); err != nil {
		return err
	}
	if err := tx.setCommand(e.Command, stateWithdrawn, reason); err != nil {
		return err
	}
	switch e.Kind {
	case kindPrompt:
		var state, owner string
		if err := tx.row(`SELECT state, command FROM message WHERE id = ?`, e.Message).Scan(&state, &owner); err != nil {
			return err
		}
		if owner == e.Command && state == stateQueued {
			if e.Replaces != "" {
				// A withdrawn second attempt leaves the message as the first attempt left it.
				return tx.setMessageState(e.Message, stateUncertain, e.Replaces)
			}
			return tx.setMessageState(e.Message, stateWithdrawn, e.Command)
		}
	case kindAnswer:
		return tx.requestFrom(e.Request, e.Command, "claimed", "open", "")
	}
	return nil
}

// markUncertain records that a claimed effect may or may not have reached
// its target. Only unique evidence or the person can settle it later. A
// second attempt, or one already flagged, is a possible duplicate, which
// says more.
func (tx *wtx) markUncertain(id, reason string) error {
	e, err := tx.effect(id)
	if err != nil || e.State != stateClaimed {
		return err
	}
	if _, err := tx.exec(`UPDATE effect SET state = 'uncertain', rev = rev + 1 WHERE id = ?`, id); err != nil {
		return err
	}
	var current string
	if err := tx.row(`SELECT reason FROM command WHERE id = ?`, e.Command).Scan(&current); err != nil {
		return err
	}
	if current == reasonPossibleDuplicate || e.Replaces != "" {
		reason = reasonPossibleDuplicate
	}
	if err := tx.setCommand(e.Command, stateUncertain, reason); err != nil {
		return err
	}
	switch e.Kind {
	case kindPrompt:
		if err := tx.setMessageState(e.Message, stateUncertain, e.Command); err != nil {
			return err
		}
		return tx.refreshHolds(e.Conversation)
	case kindAnswer:
		return tx.requestFrom(e.Request, e.Command, "claimed", "uncertain", e.Command)
	}
	return nil
}

// requestFrom moves a request owned by command from one state to another.
func (tx *wtx) requestFrom(id, command, from, to, owner string) error {
	n, err := tx.exec(`UPDATE request SET state = ?, command = ?, rev = rev + 1
		WHERE id = ? AND state = ? AND command = ?`, to, owner, id, from, command)
	if err != nil || n == 0 {
		return err
	}
	return tx.requestChanged(id)
}
