package store

import (
	"database/sql"
	"errors"
	"log/slog"
	"strings"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

// A session's terminal shows one conversation at a time, so the record has
// at most one conversation online in a session (schemaV8's one_online).
// The store keeps that itself, in the transaction that brings a
// conversation online: whatever else the session had online leaves first,
// completely, so no later write is needed for it.

// makeRoom lets every other conversation the record has online under the
// session the update puts the conversation in leave it, before the
// conversation's own row says online: SQLite checks one_online at once. It
// runs only for an update that itself says online; where the update leaves
// session or route out, the stored row decides. Superseded and direct
// conversations are not shown by a terminal and make no room.
func (tx *wtx) makeRoom(id string, u ConversationUpdate) error {
	if u.Availability != "online" {
		return nil
	}
	var session, route, superseded string
	if err := tx.row(`SELECT session, route, superseded_by FROM conversation WHERE id = ?`, id).
		Scan(&session, &route, &superseded); err != nil && err != sql.ErrNoRows {
		return err
	}
	if u.SessionID != "" {
		session = u.SessionID
	}
	if u.Route != "" {
		route = u.Route
	}
	if session == "" || route != "terminal" || superseded != "" {
		return nil
	}
	return tx.leaveSession(session, id)
}

// leaveSession takes offline every conversation but keep that the record
// has online in the session.
func (tx *wtx) leaveSession(session, keep string) error {
	ids, err := tx.strings(`SELECT id FROM conversation WHERE session = ? AND availability = 'online'
		AND route = 'terminal' AND superseded_by = '' AND id <> ?`, session, keep)
	if err != nil {
		return err
	}
	for _, id := range ids {
		if err := tx.leave(id); err != nil {
			return err
		}
	}
	return nil
}

// leave takes a conversation offline: the session shows another now. What
// it asked can no longer be answered there, so its open requests are
// cancelled with it, as when its process ends; otherwise a question the
// session asks again in the next one would be open twice. A run made up
// for such a request ends with it; the agent's records end the others.
func (tx *wtx) leave(id string) error {
	var generation string
	// A history still loading is read by nobody now: it ends as the writer
	// ends one it stops reading.
	if err := tx.row(`UPDATE conversation SET availability = 'offline',
		history_reason = CASE WHEN history = 'loading' THEN ? ELSE history_reason END,
		history = CASE WHEN history = 'loading' THEN 'unavailable' ELSE history END,
		rev = rev + 1 WHERE id = ? RETURNING generation`, HistoryCut, id).Scan(&generation); err != nil {
		return err
	}
	tx.touch(kindConversation, id)
	open, err := tx.strings(`SELECT id FROM request WHERE conversation = ? AND state IN `+pendingRequest, id)
	if err != nil {
		return err
	}
	for _, q := range open {
		if err := tx.closeRequest(Reading{ConversationID: id}, generation, q, RequestUpdate{State: "cancelled"}); err != nil {
			return err
		}
		if err := tx.endMadeUpRun(q); err != nil {
			return err
		}
	}
	return tx.refreshHolds(id)
}

// secondOnline turns one_online refusing a second conversation online in
// a session into ErrInvalid, said once in the log: it is a fault of the
// writer, which a retry would only repeat, not the disk failing.
func secondOnline(err error) error {
	var e *sqlite.Error
	if !errors.As(err, &e) || e.Code() != sqlite3.SQLITE_CONSTRAINT_UNIQUE || !strings.Contains(e.Error(), "conversation.session") {
		return nil
	}
	slog.Warn("workspace refused a second conversation online in a session")
	return invalid("a session has one conversation online")
}
