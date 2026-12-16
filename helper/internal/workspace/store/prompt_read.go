package store

import (
	"context"
	"database/sql"
)

// PendingPrompt relates a display item to its cancellable effect. This
// read grants no right to write. Only Claim does that.
type PendingPrompt struct {
	CommandID, EffectID, MessageID, State string
}

func (s *Store) PendingPrompts(ctx context.Context, conversation string) ([]PendingPrompt, error) {
	rows, err := s.read.QueryContext(ctx, `SELECT e.command,e.id,c.message,e.state FROM effect e JOIN command c ON e.command=c.id
 WHERE e.conversation=? AND e.kind='prompt' AND e.state IN ('queued','claimed') ORDER BY seq`, conversation)
	if err != nil {
		return nil, unavailable("pending prompts", err)
	}
	defer rows.Close()
	var out []PendingPrompt
	for rows.Next() {
		var p PendingPrompt
		if err := rows.Scan(&p.CommandID, &p.EffectID, &p.MessageID, &p.State); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// ProofPosition reads the cursor of the evidence reader. It must never
// advance the terminal mapper, whose positions count different records.
func (s *Store) ProofPosition(ctx context.Context, conversation, feed string) (Mark, error) {
	m := Mark{Feed: feed}
	err := s.read.QueryRowContext(ctx, `SELECT identity,position FROM source WHERE conversation=? AND feed=?`, conversation, feed).Scan(&m.Identity, &m.Position)
	if err == sql.ErrNoRows {
		return m, nil
	}
	return m, err
}
