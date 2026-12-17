package store

import (
	"context"
	"database/sql"
	"errors"
)

// ConversationByNative finds the conversation that carries an agent's own
// name for it, so a helper that started again finds the conversation it
// named before instead of starting a second one. It returns this
// session's conversation with the name, else one with the name that no
// live agent serves (the one naming would merge into), else ErrNotFound.
// A conversation merged into another is never returned. It only reads.
func (s *Store) ConversationByNative(ctx context.Context, agent, native, session string) (string, error) {
	if agent == "" || native == "" {
		return "", ErrNotFound
	}
	var id string
	err := s.read.QueryRowContext(ctx, `SELECT id FROM conversation WHERE agent = ? AND native = ? AND superseded_by = ''
		AND (session = ? OR availability <> 'online')
		ORDER BY CASE WHEN session = ? THEN 0 ELSE 1 END, rowid LIMIT 1`, agent, native, session, session).Scan(&id)
	switch {
	case err == sql.ErrNoRows:
		return "", ErrNotFound
	case err != nil:
		return "", unavailable("conversation by name", err)
	}
	return id, nil
}

// UnnamedShown finds the conversation a session showed last while its
// agent had not named it, among those still online, and the generation it
// was recorded under, so a helper that started again carries on an
// unnamed chat where it was recorded. It returns ErrNotFound when there
// is none. It only reads.
func (s *Store) UnnamedShown(ctx context.Context, session string) (id, generation string, err error) {
	err = s.read.QueryRowContext(ctx, `SELECT id, generation FROM conversation WHERE session = ? AND native = '' AND superseded_by = ''
		AND availability = 'online' ORDER BY updated_at DESC, rowid DESC LIMIT 1`, session).Scan(&id, &generation)
	switch {
	case err == sql.ErrNoRows:
		return "", "", ErrNotFound
	case err != nil:
		return "", "", unavailable("unnamed conversation", err)
	}
	return id, generation, nil
}

// NativeOf returns the agent's own name recorded for a conversation, ""
// while it has none, or ErrNotFound. It only reads.
func (s *Store) NativeOf(ctx context.Context, id string) (string, error) {
	var native string
	err := s.read.QueryRowContext(ctx, `SELECT native FROM conversation WHERE id = ?`, id).Scan(&native)
	switch {
	case err == sql.ErrNoRows:
		return "", ErrNotFound
	case err != nil:
		return "", unavailable("conversation name", err)
	}
	return native, nil
}

// Online is a conversation recorded as online: its id, its agent, the
// agent's own name for it, how far its history was recorded as read,
// and the generation it is recorded under.
type Online struct{ ID, Agent, Native, History, HistoryReason, Generation string }

// OnlineOf lists the conversations recorded as online in a session, so a
// helper that started again can tell the one its terminal shows from one
// it has left meanwhile. It only reads.
func (s *Store) OnlineOf(ctx context.Context, session string) ([]Online, error) {
	rows, err := s.read.QueryContext(ctx, `SELECT id, agent, native, history, history_reason, generation FROM conversation WHERE session = ? AND superseded_by = ''
		AND availability = 'online' ORDER BY rowid`, session)
	if err != nil {
		return nil, unavailable("online conversations", err)
	}
	defer rows.Close()
	var out []Online
	for rows.Next() {
		var o Online
		if err := rows.Scan(&o.ID, &o.Agent, &o.Native, &o.History, &o.HistoryReason, &o.Generation); err != nil {
			return nil, unavailable("online conversations", err)
		}
		out = append(out, o)
	}
	if err := rows.Err(); err != nil {
		return nil, unavailable("online conversations", err)
	}
	return out, nil
}

// NativesOf lists the agent's own ids of every run and request a
// conversation holds, of any process: what was run and asked before now,
// so a turn a feed sends again is told from a new process's.
func (s *Store) NativesOf(ctx context.Context, conversation string) ([]string, error) {
	rows, err := s.read.QueryContext(ctx, `SELECT native FROM run WHERE conversation = ?
		UNION SELECT native FROM request WHERE conversation = ?`, conversation, conversation)
	if err != nil {
		return nil, unavailable("recorded runs", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			return nil, unavailable("recorded runs", err)
		}
		out = append(out, n)
	}
	if err := rows.Err(); err != nil {
		return nil, unavailable("recorded runs", err)
	}
	return out, nil
}

// FencedRequest is a request a conversation recorded: the agent's id for
// it, the occurrence it was asked under ("" when its transport gives
// none) and the agent's id of its run.
type FencedRequest struct{ Native, Occurrence, Run string }

// FenceOf lists every run and request a conversation holds, of any
// process, with what tells a request apart when its id is used again: a
// process started later may reuse an id its transport numbers afresh,
// under another occurrence or on another run.
func (s *Store) FenceOf(ctx context.Context, conversation string) (runs []string, requests []FencedRequest, err error) {
	runRows, err := s.read.QueryContext(ctx, `SELECT native FROM run WHERE conversation = ?`, conversation)
	if err != nil {
		return nil, nil, unavailable("recorded runs", err)
	}
	defer runRows.Close()
	for runRows.Next() {
		var n string
		if err := runRows.Scan(&n); err != nil {
			return nil, nil, unavailable("recorded runs", err)
		}
		runs = append(runs, n)
	}
	if err := runRows.Err(); err != nil {
		return nil, nil, unavailable("recorded runs", err)
	}
	rows, err := s.read.QueryContext(ctx, `SELECT q.native, q.occurrence, COALESCE(r.native, '') FROM request q
		LEFT JOIN run r ON r.id = q.run WHERE q.conversation = ?`, conversation)
	if err != nil {
		return nil, nil, unavailable("recorded requests", err)
	}
	defer rows.Close()
	for rows.Next() {
		var f FencedRequest
		if err := rows.Scan(&f.Native, &f.Occurrence, &f.Run); err != nil {
			return nil, nil, unavailable("recorded requests", err)
		}
		requests = append(requests, f)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, unavailable("recorded requests", err)
	}
	return runs, requests, nil
}

// StartOf returns the start of its session a conversation was last taken
// up under (ConversationUpdate.Start), and false for one not recorded.
func (s *Store) StartOf(ctx context.Context, conversation string) (int, bool, error) {
	var n int
	err := s.read.QueryRowContext(ctx, `SELECT start FROM conversation WHERE id = ?`, conversation).Scan(&n)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, unavailable("recorded start", err)
	}
	return n, true, nil
}
