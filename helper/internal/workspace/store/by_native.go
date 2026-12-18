package store

import (
	"context"
	"database/sql"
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
// while it has none, or ErrNotFound. One merged into another goes by that
// one's name: its own was taken from it, and it is never named again. It
// only reads.
func (s *Store) NativeOf(ctx context.Context, id string) (string, error) {
	var native string
	cur, err := currentOf(s.read, ctx, id)
	if err == nil {
		err = s.read.QueryRowContext(ctx, `SELECT native FROM conversation WHERE id = ?`, cur).Scan(&native)
	}
	switch {
	case err == sql.ErrNoRows || err == ErrNotFound:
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

// Fenced names a run or request of an earlier start: the agent's id for
// it, for a request the occurrence it was asked under ("" when its
// transport gives none) and the agent's id of its run, and the start of
// the session it belongs to.
type Fenced struct {
	Native, Occurrence, Run string
	Start                   int
}

// FenceOf lists the runs and requests a conversation holds of session at
// a start before start: those of processes that went, however often the
// helper restarted since. Starts compare only within one session; a row
// recorded before starts were has none and counts as start 0 of the
// session its conversation shows.
func (s *Store) FenceOf(ctx context.Context, conversation, session string, start int) (runs, requests []Fenced, err error) {
	const owner = `CASE WHEN x.session <> '' THEN x.session ELSE (SELECT c.session FROM conversation c WHERE c.id = x.conversation) END = ? AND x.start < ?`
	runRows, err := s.read.QueryContext(ctx, `SELECT x.native, x.start FROM run x WHERE x.conversation = ? AND `+owner,
		conversation, session, start)
	if err != nil {
		return nil, nil, unavailable("recorded runs", err)
	}
	defer runRows.Close()
	for runRows.Next() {
		var f Fenced
		if err := runRows.Scan(&f.Native, &f.Start); err != nil {
			return nil, nil, unavailable("recorded runs", err)
		}
		runs = append(runs, f)
	}
	if err := runRows.Err(); err != nil {
		return nil, nil, unavailable("recorded runs", err)
	}
	rows, err := s.read.QueryContext(ctx, `SELECT x.native, x.occurrence, COALESCE(r.native, ''), x.start FROM request x
		LEFT JOIN run r ON r.id = x.run WHERE x.conversation = ? AND `+owner, conversation, session, start)
	if err != nil {
		return nil, nil, unavailable("recorded requests", err)
	}
	defer rows.Close()
	for rows.Next() {
		var f Fenced
		if err := rows.Scan(&f.Native, &f.Occurrence, &f.Run, &f.Start); err != nil {
			return nil, nil, unavailable("recorded requests", err)
		}
		requests = append(requests, f)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, unavailable("recorded requests", err)
	}
	return runs, requests, nil
}

// ownerOf is the session and start a run or request recorded now belongs
// to: the one the update names (an empty session is the conversation's),
// unless the conversation already holds the same run, or the same ask
// (id and occurrence), of that session under a lower start. Then it is
// that start's, read again by a later process: a replay keeps its
// original owner, also when it arrives in the reading that merges its
// conversation into the one that held it. table is run or request.
func (tx *wtx) ownerOf(table, conversation, native, occurrence, session string, start int) (string, int, error) {
	if session == "" {
		if err := tx.row(`SELECT session FROM conversation WHERE id = ?`, conversation).Scan(&session); err != nil {
			return "", 0, err
		}
	}
	same := `x.conversation = ? AND x.native = ? AND x.start < ?
		AND CASE WHEN x.session <> '' THEN x.session ELSE (SELECT c.session FROM conversation c WHERE c.id = x.conversation) END = ?`
	args := []any{conversation, native, start, session}
	if table == "request" {
		if occurrence == "" {
			return session, start, nil
		}
		same += ` AND x.occurrence = ?`
		args = append(args, occurrence)
	}
	var earlier sql.NullInt64
	if err := tx.row(`SELECT MIN(x.start) FROM `+table+` x WHERE `+same, args...).Scan(&earlier); err != nil {
		return "", 0, err
	}
	if earlier.Valid {
		start = int(earlier.Int64)
	}
	return session, start, nil
}
