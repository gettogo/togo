package store

import (
	"database/sql"

	"github.com/gettogo/togo/helper/internal/harness"
)

// waitingKey is the source key of a conversation's waiting note. No agent's
// entry has it.
const waitingKey = "togo:waiting"

// WaitingNote says whether the conversation shows a note that messages
// wait: Item is the note, nil for none.
type WaitingNote struct{ Item *harness.Item }

// showWaiting adds the conversation's waiting note or takes it away. The
// note is no work of the agent's: it is on no run, does not move the
// conversation among others, and leaves nothing behind.
func (tx *wtx) showWaiting(conversation string, n *WaitingNote) error {
	if n == nil {
		return nil
	}
	var id string
	var revision int64
	err := tx.row(`SELECT id, rev FROM message WHERE conversation = ? AND source_key = ?`, conversation, waitingKey).Scan(&id, &revision)
	switch {
	case err != nil && err != sql.ErrNoRows:
		return err
	case err == sql.ErrNoRows && n.Item != nil:
		return tx.addWaiting(conversation, *n.Item)
	case err == sql.ErrNoRows || n.Item != nil:
		return nil
	}
	// Whoever read as far as the note read what came before it.
	if _, err := tx.exec(`UPDATE conversation SET read_through = COALESCE((SELECT id FROM message WHERE conversation = ?1
		AND position < (SELECT position FROM message WHERE id = ?2) ORDER BY position DESC LIMIT 1), '')
		WHERE id = ?1 AND read_through = ?2`, conversation, id); err != nil {
		return err
	}
	if _, err := tx.exec(`DELETE FROM message WHERE id = ?`, id); err != nil {
		return err
	}
	if tx.removed == nil {
		tx.removed = map[ref]string{}
	}
	tx.removed[ref{kindMessage, id}] = rev(revision + 1)
	tx.touch(kindMessage, id)
	if _, err := tx.exec(`UPDATE conversation SET latest_message = COALESCE((SELECT id FROM message WHERE conversation = ?1
		ORDER BY position DESC LIMIT 1), '') WHERE id = ?1`, conversation); err != nil {
		return err
	}
	// A reply being written to the note, or sent to it, replies to nothing.
	if n, err := tx.exec(`UPDATE draft SET reply_to = '', rev = rev + 1 WHERE conversation = ? AND reply_to = ?`, conversation, id); err != nil {
		return err
	} else if n > 0 {
		tx.touch(kindDraft, conversation)
	}
	replies, err := tx.strings(`SELECT id FROM message WHERE conversation = ? AND reply_to = ?`, conversation, id)
	if err != nil {
		return err
	}
	for _, m := range replies {
		if _, err := tx.exec(`UPDATE message SET reply_to = '', rev = rev + 1 WHERE id = ?`, m); err != nil {
			return err
		}
		tx.touch(kindMessage, m)
	}
	return tx.bumpConversation(conversation)
}

func (tx *wtx) addWaiting(conversation string, it harness.Item) error {
	id := tx.s.opts.NewID()
	it.ID = id
	item, err := encodeItem(&it)
	if err != nil {
		return err
	}
	var updated int64
	if err := tx.row(`SELECT updated_at FROM conversation WHERE id = ?`, conversation).Scan(&updated); err != nil {
		return err
	}
	at := it.At.UnixMilli()
	if _, err := tx.addMessage(conversation, message{ID: id, Author: "agent", Item: item, State: "complete", SourceKey: waitingKey, At: at}); err != nil {
		return err
	}
	_, err = tx.exec(`UPDATE conversation SET updated_at = ? WHERE id = ?`, updated, conversation)
	return err
}
