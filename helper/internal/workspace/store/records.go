package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
)

// querier is a read transaction, a write transaction or the reader pool.
type querier interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

// joinIDs keeps attachment lists in one column. IDs are opaque but never
// contain a newline, which the wire schema's ID rules already exclude.
func joinIDs(ids []string) string { return strings.Join(ids, "\n") }

func splitIDs(s string) []string {
	if s == "" {
		return nil
	}
	return strings.Split(s, "\n")
}

type message struct {
	ID, Author, Body, Item, Request, State, Run, Command, SourceKey, ReplyTo, Attachments string
	At                                                                                    int64
}

// addMessage gives the message the next position in its conversation.
// Positions are never reused, even if a message is later removed.
func (tx *wtx) addMessage(conversation string, m message) (string, error) {
	if m.ID == "" {
		m.ID = tx.s.opts.NewID()
	}
	if m.At == 0 {
		m.At = tx.now()
	}
	var position int64
	if err := tx.row(`UPDATE conversation SET next_position = next_position + 1, latest_message = ?,
		updated_at = MAX(updated_at, ?), rev = rev + 1 WHERE id = ? RETURNING next_position - 1`,
		m.ID, m.At, conversation).Scan(&position); err != nil {
		return "", err
	}
	var key any
	if m.SourceKey != "" {
		key = m.SourceKey
	}
	_, err := tx.exec(`INSERT INTO message(id, conversation, position, author, body, item, request, state, run, command,
		source_key, reply_to, attachments, at, rev) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,1)`,
		m.ID, conversation, position, m.Author, m.Body, m.Item, m.Request, m.State, m.Run, m.Command, key,
		m.ReplyTo, m.Attachments, m.At)
	if err != nil {
		return "", err
	}
	tx.touch(kindConversation, conversation)
	tx.touch(kindMessage, m.ID)
	return m.ID, nil
}

type requestRow struct {
	ID, Conversation, Generation, Run, Native, Question, Action, Choices, State, Mode, Expires, Command string
	Rev                                                                                                 int64
}

const requestCols = `id, conversation, generation, run, native, question, action, choices, state, mode, expires, command, rev`

func scanRequest(row interface{ Scan(...any) error }) (requestRow, error) {
	var r requestRow
	err := row.Scan(&r.ID, &r.Conversation, &r.Generation, &r.Run, &r.Native, &r.Question, &r.Action, &r.Choices,
		&r.State, &r.Mode, &r.Expires, &r.Command, &r.Rev)
	if err == sql.ErrNoRows {
		return r, ErrNotFound
	}
	return r, err
}

func (tx *wtx) request(id string) (requestRow, error) {
	return scanRequest(tx.row(`SELECT `+requestCols+` FROM request WHERE id = ?`, id))
}

func (r requestRow) hasChoice(id string) bool {
	var choices []struct {
		ID string `json:"id"`
	}
	if json.Unmarshal([]byte(r.Choices), &choices) != nil {
		return false
	}
	for _, c := range choices {
		if c.ID == id {
			return true
		}
	}
	return false
}

// promptHold says why a prompt may not be typed now. A pending request
// holds every prompt, because typed text would become its answer. A queued
// prompt also waits for the active run to end.
func (tx *wtx) promptHold(conversation, mode string) (reason, blocking string, err error) {
	err = tx.row(`SELECT id FROM request WHERE conversation = ? AND state IN `+pendingRequest+`
		ORDER BY rowid LIMIT 1`, conversation).Scan(&blocking)
	if err == nil {
		return reasonRequestPending, blocking, nil
	}
	if err != sql.ErrNoRows {
		return "", "", err
	}
	if mode == "queue" {
		var active string
		if err := tx.row(`SELECT active_run FROM conversation WHERE id = ?`, conversation).Scan(&active); err != nil {
			return "", "", err
		}
		if active != "" {
			return reasonRunActive, "", nil
		}
	}
	return "", "", nil
}

// refreshHolds brings the hold of every queued prompt in a conversation up
// to date. Holding and releasing changes the receipt's revision, so every
// device sees why a message waits and when it stops waiting.
func (tx *wtx) refreshHolds(conversation string) error {
	rows, err := tx.QueryContext(tx.ctx, `SELECT id, command, mode, hold, blocking FROM effect
		WHERE conversation = ? AND state = 'queued' AND kind = 'prompt'`, conversation)
	if err != nil {
		return err
	}
	type held struct{ id, command, mode, hold, blocking string }
	var all []held
	for rows.Next() {
		var h held
		if err := rows.Scan(&h.id, &h.command, &h.mode, &h.hold, &h.blocking); err != nil {
			rows.Close()
			return err
		}
		all = append(all, h)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, h := range all {
		hold, blocking, err := tx.promptHold(conversation, h.mode)
		if err != nil {
			return err
		}
		if hold == h.hold && blocking == h.blocking {
			continue
		}
		if _, err := tx.exec(`UPDATE effect SET hold = ?, blocking = ?, rev = rev + 1 WHERE id = ?`, hold, blocking, h.id); err != nil {
			return err
		}
		if err := tx.bumpReceipt(h.command); err != nil {
			return err
		}
	}
	return nil
}
