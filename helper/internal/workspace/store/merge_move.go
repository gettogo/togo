package store

import "database/sql"

// conversationState is what a conversation says about the agent serving it.
type conversationState struct {
	generation, availability, session, status, offered, activeRun string
}

func (tx *wtx) conversationState(id string) (conversationState, error) {
	var c conversationState
	err := tx.row(`SELECT generation, availability, session, status, offered, active_run FROM conversation WHERE id = ?`, id).
		Scan(&c.generation, &c.availability, &c.session, &c.status, &c.offered, &c.activeRun)
	return c, err
}

// merge makes loser part of winner, in the transaction of the reading
// that named live, one of the two. The agent running now is live's, so
// whichever of the two belongs to an earlier agent process first ends that
// generation: its queued work is withdrawn and its requests are closed, as
// for any new process. Then the winner takes the live agent and everything
// of the loser that still matters: runs, requests with their ids, queued
// and sent work, messages at new positions after its own, sources, and an
// unsent draft when it has none. The loser stays as an ended record that
// points at the winner and offers nothing.
func (tx *wtx) merge(winner, loser, live, native string, dropped bool) error {
	now, err := tx.conversationState(live)
	if err != nil {
		return err
	}
	for _, id := range []string{winner, loser} {
		c, err := tx.conversationState(id)
		if err != nil {
			return err
		}
		if c.generation != now.generation {
			if err := tx.endGeneration(Reading{ConversationID: id}, c.generation); err != nil {
				return err
			}
		}
	}
	// The folder that supplied the old capture may no longer be the
	// folder of the surviving conversation.
	if err := tx.clearChanges(loser); err != nil {
		return err
	}
	if err := tx.moveRuns(winner, loser); err != nil {
		return err
	}
	requests, err := tx.strings(`SELECT id FROM request WHERE conversation = ?`, loser)
	if err != nil {
		return err
	}
	if _, err := tx.exec(`UPDATE request SET conversation = ?, rev = rev + 1 WHERE conversation = ?`, winner, loser); err != nil {
		return err
	}
	for _, id := range requests {
		tx.touch(kindRequest, id)
	}
	if _, err := tx.exec(`UPDATE effect SET conversation = ? WHERE conversation = ?`, winner, loser); err != nil {
		return err
	}
	commands, err := tx.strings(`SELECT id FROM command WHERE conversation = ? AND state IN ('accepted', 'uncertain')`, loser)
	if err != nil {
		return err
	}
	for _, id := range commands {
		if _, err := tx.exec(`UPDATE command SET conversation = ?, rev = rev + 1 WHERE id = ?`, winner, id); err != nil {
			return err
		}
		tx.touch(kindReceipt, id)
	}
	step("merge.moved")
	if err := tx.moveMessages(winner, loser); err != nil {
		return err
	}
	if _, err := tx.exec(`UPDATE OR IGNORE source SET conversation = ? WHERE conversation = ?`, winner, loser); err != nil {
		return err
	}
	if err := tx.moveDraft(winner, loser); err != nil {
		return err
	}
	if err := tx.carryTitle(winner, loser, live, dropped); err != nil {
		return err
	}
	if _, err := tx.exec(`UPDATE conversation SET native = '', superseded_by = ?, availability = 'ended', offered = '',
		active_run = '', rev = rev + 1 WHERE id = ?`, winner, loser); err != nil {
		return err
	}
	// A split given to an ended process is never used again once merged
	// away: its process reports to a new one (splitFor).
	if _, err := tx.exec(`DELETE FROM split WHERE target = ?`, loser); err != nil {
		return err
	}
	// The winner takes the live one's place; it makes room as any arrival does.
	if err := tx.makeRoom(winner, ConversationUpdate{Availability: now.availability, SessionID: now.session}); err != nil {
		return err
	}
	if _, err := tx.exec(`UPDATE conversation SET native = ?, generation = ?, availability = ?, session = ?, status = ?,
		offered = ?, active_run = ?, updated_at = MAX(updated_at, ?), rev = rev + 1 WHERE id = ?`, native, now.generation,
		now.availability, now.session, now.status, now.offered, now.activeRun, tx.now(), winner); err != nil {
		return err
	}
	tx.touch(kindConversation, loser)
	tx.touch(kindConversation, winner)
	return tx.refreshHolds(winner)
}

// moveRuns moves the loser's runs. A run whose agent id the winner already
// uses in the same generation keeps its own under a suffix, so the two
// stay apart.
func (tx *wtx) moveRuns(winner, loser string) error {
	runs, err := tx.strings(`SELECT id FROM run WHERE conversation = ?`, loser)
	if err != nil {
		return err
	}
	for _, id := range runs {
		if _, err := tx.exec(`UPDATE run SET native = native || '~' || id WHERE id = ? AND EXISTS (SELECT 1 FROM run w
			WHERE w.conversation = ? AND w.generation = run.generation AND w.native = run.native)`, id, winner); err != nil {
			return err
		}
		if _, err := tx.exec(`UPDATE run SET conversation = ?, rev = rev + 1 WHERE id = ?`, winner, id); err != nil {
			return err
		}
		tx.touch(kindRun, id)
	}
	return nil
}

// moveMessages appends the loser's messages to the winner in their order.
// An entry the winner already holds under the same source key, which a
// resumed agent reads again, stays behind with the loser.
func (tx *wtx) moveMessages(winner, loser string) error {
	rows, err := tx.QueryContext(tx.ctx, `SELECT id FROM message m WHERE conversation = ? AND NOT (source_key IS NOT NULL
		AND EXISTS (SELECT 1 FROM message w WHERE w.conversation = ? AND w.source_key = m.source_key)) ORDER BY position`, loser, winner)
	if err != nil {
		return err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, id := range ids {
		var position int64
		if err := tx.row(`UPDATE conversation SET next_position = next_position + 1, latest_message = ?
			WHERE id = ? RETURNING next_position - 1`, id, winner).Scan(&position); err != nil {
			return err
		}
		if _, err := tx.exec(`UPDATE message SET conversation = ?, position = ?, rev = rev + 1 WHERE id = ?`, winner, position, id); err != nil {
			return err
		}
		tx.touch(kindMessage, id)
	}
	return nil
}

// moveDraft gives the winner the loser's unsent draft when its own is
// empty. When both hold words, each keeps its own: the loser's stays
// readable under the record left behind, so nothing typed is lost.
func (tx *wtx) moveDraft(winner, loser string) error {
	var text, replyTo, attachments string
	err := tx.row(`SELECT text, reply_to, attachments FROM draft WHERE conversation = ?`, loser).Scan(&text, &replyTo, &attachments)
	if err == sql.ErrNoRows || (err == nil && text == "" && attachments == "") {
		return nil
	}
	if err != nil {
		return err
	}
	var empty bool
	if err := tx.row(`SELECT text = '' AND attachments = '' FROM draft WHERE conversation = ?`, winner).Scan(&empty); err != nil || !empty {
		return err
	}
	if _, err := tx.exec(`UPDATE draft SET text = ?, reply_to = ?, attachments = ?, rev = rev + 1 WHERE conversation = ?`,
		text, replyTo, attachments, winner); err != nil {
		return err
	}
	if _, err := tx.exec(`UPDATE draft SET text = '', reply_to = '', attachments = '', rev = rev + 1 WHERE conversation = ?`, loser); err != nil {
		return err
	}
	tx.touch(kindDraft, winner)
	tx.touch(kindDraft, loser)
	return nil
}
