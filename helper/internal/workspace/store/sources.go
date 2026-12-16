package store

import (
	"context"
)

// SourceState is how far one source of a conversation has been committed.
// Current marks the source written last, under the conversation's present
// generation; there is at most one.
type SourceState struct {
	Feed, Identity string
	Position       int64
	Current        bool
	// Generation is the agent process the source was read from. A feed
	// belongs to one process; another process starts a feed of its own.
	Generation string
}

// Sources returns every source recorded for a conversation, oldest first:
// its identity and the last position a reading committed. A reader
// starting again can carry on the current source instead of opening a new
// one, and delivery can tell after a crash how far the record goes.
func (s *Store) Sources(ctx context.Context, conversationID string) ([]SourceState, error) {
	rows, err := s.read.QueryContext(ctx, `SELECT s.feed, s.identity, s.position, s.generation,
		s.generation = c.generation AND s.serial = (SELECT MAX(serial) FROM source WHERE conversation = s.conversation)
		FROM source s JOIN conversation c ON c.id = s.conversation WHERE s.conversation = ? ORDER BY s.serial`, conversationID)
	if err != nil {
		return nil, unavailable("sources", err)
	}
	defer rows.Close()
	var out []SourceState
	for rows.Next() {
		var src SourceState
		if err := rows.Scan(&src.Feed, &src.Identity, &src.Position, &src.Generation, &src.Current); err != nil {
			return nil, err
		}
		out = append(out, src)
	}
	return out, rows.Err()
}
