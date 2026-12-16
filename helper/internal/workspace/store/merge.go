package store

import (
	"context"
	"database/sql"
)

// reasonMerged refuses a command naming a conversation that was merged;
// the receipt names the conversation to repeat it in.
const reasonMerged = "conversation_merged"

// current follows a conversation's merges to the one that holds it now.
func (tx *wtx) current(id string) (string, error) {
	for range 16 {
		var next string
		if err := tx.row(`SELECT superseded_by FROM conversation WHERE id = ?`, id).Scan(&next); err != nil {
			return "", notFound(err)
		}
		if next == "" {
			return id, nil
		}
		id = next
	}
	return "", invalid("conversation merges form a loop")
}

// Current returns the id a conversation goes by now: itself, or the
// conversation it was merged into.
func (s *Store) Current(ctx context.Context, id string) (string, error) {
	for range 16 {
		var next string
		if err := s.read.QueryRowContext(ctx, `SELECT superseded_by FROM conversation WHERE id = ?`, id).Scan(&next); err != nil {
			if err == sql.ErrNoRows {
				return "", ErrNotFound
			}
			return "", unavailable("current", err)
		}
		if next == "" {
			return id, nil
		}
		id = next
	}
	return "", invalid("conversation merges form a loop")
}

// nameConversation gives a conversation its agent's own name. Normally
// nothing else has it, and the conversation keeps its id. When an older or
// newer conversation of the same agent already has it, the two are one
// conversation to the person: the older one wins and the other is merged
// into it. It returns the conversation the rest of the reading belongs to.
func (tx *wtx) nameConversation(id, native string) (string, error) {
	var agent, name string
	if err := tx.row(`SELECT agent, native FROM conversation WHERE id = ?`, id).Scan(&agent, &name); err != nil {
		return "", err
	}
	switch {
	case name == native:
		return id, nil
	case name != "":
		return "", invalid("a named conversation cannot take another name")
	}
	var other string
	err := tx.row(`SELECT id FROM conversation WHERE agent = ? AND native = ? AND id <> ?`, agent, native, id).Scan(&other)
	if err == sql.ErrNoRows {
		_, err := tx.exec(`UPDATE conversation SET native = ? WHERE id = ?`, native, id)
		return id, err
	}
	if err != nil {
		return "", err
	}
	winner, loser := other, id
	var older bool
	if err := tx.row(`SELECT (SELECT rowid FROM conversation WHERE id = ?) < (SELECT rowid FROM conversation WHERE id = ?)`,
		id, other).Scan(&older); err != nil {
		return "", err
	}
	if older {
		winner, loser = id, other
	}
	return winner, tx.merge(winner, loser, id, native)
}
