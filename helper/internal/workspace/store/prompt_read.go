package store

import (
	"context"
	"database/sql"
)

// AwaitingAgent is an accepted receipt waiting for the agent's own record.
const AwaitingAgent = "awaiting_agent"

// PendingPrompt relates a display item to its cancellable effect. This
// read grants no right to write. Only Claim does that.
type PendingPrompt struct {
	Mode, QueueOwner                             string
	Released                                     bool
	CommandID, EffectID, MessageID, State        string
	Generation, Text, Proof, Correlation, Reason string
}

func (s *Store) PendingPrompts(ctx context.Context, conversation string) ([]PendingPrompt, error) {
	rows, err := s.read.QueryContext(ctx, `SELECT e.mode,e.command,e.id,c.message,e.state,e.generation,e.payload,e.correlation,c.reason FROM effect e JOIN command c ON e.command=c.id
 WHERE e.conversation=? AND e.kind='prompt' AND (e.state IN ('queued','claimed')
 OR (e.state='uncertain' AND e.stale=0 AND c.resolution='')) ORDER BY seq`, conversation)
	if err != nil {
		return nil, unavailable("pending prompts", err)
	}
	defer rows.Close()
	var out []PendingPrompt
	for rows.Next() {
		var p PendingPrompt
		var raw string
		if err := rows.Scan(&p.Mode, &p.CommandID, &p.EffectID, &p.MessageID, &p.State, &p.Generation, &raw, &p.Correlation, &p.Reason); err != nil {
			return nil, err
		}
		data, err := decodePayload(raw)
		if err != nil {
			return nil, err
		}
		p.Text, p.Proof = data.Text, data.Proof
		p.QueueOwner, p.Released = data.QueueOwner, data.Released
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

// PromptRetired reports whether later evidence must no longer be used for
// this prompt. Retirement belongs to the attempts, not the person's receipt.
func (s *Store) PromptRetired(ctx context.Context, command string) (bool, error) {
	var stale bool
	err := s.read.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM effect WHERE kind='prompt' AND command=? AND stale=1)", command).Scan(&stale)
	if err != nil {
		return false, unavailable("prompt retirement", err)
	}
	return stale, nil
}
