package store

import (
	"context"
	"database/sql"
)

// reasonMerged refuses a command naming a conversation that was merged;
// the receipt names the conversation to repeat it in.
const reasonMerged = "conversation_merged"

// current follows a conversation's merges to the one that holds it now.
func (tx *wtx) current(id string) (string, error) { return currentOf(tx.Tx, tx.ctx, id) }

// Current returns the id a conversation goes by now: itself, or the
// conversation it was merged into.
func (s *Store) Current(ctx context.Context, id string) (string, error) {
	out, err := currentOf(s.read, ctx, id)
	if err != nil && err != ErrNotFound {
		err = unavailable("current", err)
	}
	return out, err
}

func currentOf(q querier, ctx context.Context, id string) (string, error) {
	for range 16 {
		var next string
		if err := q.QueryRowContext(ctx, `SELECT superseded_by FROM conversation WHERE id = ?`, id).Scan(&next); err != nil {
			return "", notFound(err)
		}
		if next == "" {
			return id, nil
		}
		id = next
	}
	return "", invalid("conversation merges form a loop")
}

// nameConversation gives a conversation its agent's own name. Normally
// nothing else has the name and the conversation keeps its id. When a conversation of the
// same agent that no live agent serves has it, the two are one
// conversation to the person: the older one wins and the other is merged
// into it. It returns the conversation the rest of the reading belongs to.
func (tx *wtx) nameConversation(id, native string) (string, error) {
	var agent, name string
	var online bool
	if err := tx.row(`SELECT agent, native, availability = 'online' FROM conversation WHERE id = ?`, id).
		Scan(&agent, &name, &online); err != nil {
		return "", err
	}
	switch {
	case name == native && !online:
		return id, nil
	case name == native:
		// Named before, live now: one of its name that was live then, and
		// left since, was passed over and is merged now, also after a
		// restart that remembers nothing of it.
	case name != "":
		return "", invalid("a named conversation cannot take another name")
	}
	// Only a conversation no live agent serves may be merged: taking one
	// from a live agent would leave its terminal waiting where nobody sees
	// it. Two live agents on one name both keep it.
	var other string
	err := tx.row(`SELECT id FROM conversation WHERE agent = ? AND native = ? AND id <> ? AND superseded_by = ''
		AND availability <> 'online' ORDER BY rowid LIMIT 1`, agent, native, id).Scan(&other)
	if err == sql.ErrNoRows {
		if name == native {
			return id, nil
		}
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
