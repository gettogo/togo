package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/gettogo/togo/helper/internal/inspection"
	"github.com/gettogo/togo/helper/internal/wire/workspace"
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
	position, err := tx.nextPosition(conversation, m.ID, m.At)
	if err != nil {
		return "", err
	}
	var key any
	if m.SourceKey != "" {
		key = m.SourceKey
	}
	_, err = tx.exec(`INSERT INTO message(id, conversation, position, author, body, item, request, state, run, command,
		source_key, reply_to, attachments, at, rev) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,1)`,
		m.ID, conversation, position, m.Author, m.Body, m.Item, m.Request, m.State, m.Run, m.Command, key,
		m.ReplyTo, m.Attachments, m.At)
	if err != nil {
		return "", err
	}
	tx.touch(kindMessage, m.ID)
	return m.ID, nil
}

type requestRow struct {
	ID, Conversation, Generation, Run, Native, Question, Action, Choices, State, Mode, Expires, Command string
	Decision, Choice, Form, Unanswerable, Picks                                                         string
	Rev                                                                                                 int64
}

const requestCols = `id, conversation, generation, run, native, question, action, choices, state, mode, expires, command,
	decision, choice, form, unanswerable, picks, rev`

func scanRequest(row interface{ Scan(...any) error }) (requestRow, error) {
	var r requestRow
	err := row.Scan(&r.ID, &r.Conversation, &r.Generation, &r.Run, &r.Native, &r.Question, &r.Action, &r.Choices,
		&r.State, &r.Mode, &r.Expires, &r.Command, &r.Decision, &r.Choice, &r.Form, &r.Unanswerable, &r.Picks, &r.Rev)
	if err == sql.ErrNoRows {
		return r, ErrNotFound
	}
	return r, err
}

func (tx *wtx) request(id string) (requestRow, error) {
	return scanRequest(tx.row(`SELECT `+requestCols+` FROM request WHERE id = ?`, id))
}

const reasonExpired = "expired"

// requestGone says why a request can no longer take an answer although
// nobody closed it: its deadline has passed, or it is a live request and
// the agent has left it: the run that asked ended, or a later run asks
// under the same id, which an answer to it would reach instead. That
// another run is the active one says nothing by itself: a request asked
// in a turn the terminal had not read yet waits on a run of its own while
// the turn it belongs to becomes the active one, and the agent still
// waits on it.
func (tx *wtx) requestGone(r requestRow) (string, error) {
	if r.Expires != "" {
		deadline, err := time.Parse(time.RFC3339Nano, r.Expires)
		if err != nil || !tx.s.opts.Now().Before(deadline) {
			return reasonExpired, nil
		}
	}
	if r.Mode == "live" {
		var ended int64
		var again bool
		// Later is by when the runs started and, for two in the same
		// millisecond, by which request was recorded first. Whether the
		// later one is still open does not matter: the agent asked anew.
		err := tx.row(`SELECT u.ended_at, EXISTS(SELECT 1 FROM request o JOIN run v ON v.id = o.run
			WHERE o.conversation = q.conversation AND o.generation = q.generation AND o.native = q.native AND o.id <> q.id
			AND (v.started_at, o.rowid) > (u.started_at, q.rowid))
			FROM request q JOIN run u ON u.id = q.run WHERE q.id = ?`, r.ID).Scan(&ended, &again)
		if err != nil {
			return "", err
		}
		if ended != 0 || again {
			return reasonRequestClosed, nil
		}
	}
	return "", nil
}

// mayAnswer holds an answer to what the person was shown, whatever the
// client offered them: a request not shown whole takes a deny alone.
func (r requestRow) mayAnswer(in Answer) bool {
	var action workspace.Action
	if json.Unmarshal([]byte(r.Action), &action) != nil {
		return false
	}
	if in.PlaceUnseen {
		action = action.WithoutPlace()
	}
	if action.Whole() {
		return true
	}
	var choices []workspace.Choice
	return in.Answers == nil && in.Text == "" && json.Unmarshal([]byte(r.Choices), &choices) == nil &&
		slices.ContainsFunc(action.Offered(choices), func(c workspace.Choice) bool { return c.ID == in.ChoiceID })
}

// refusedFor is why mayAnswer took no answer.
func (r requestRow) refusedFor(in Answer) string {
	var action workspace.Action
	if in.PlaceUnseen && json.Unmarshal([]byte(r.Action), &action) == nil && action.Elsewhere {
		return inspection.NotShownPlace
	}
	return reasonIncomplete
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
		var active, availability, offered string
		var unproven bool
		err := tx.row(`SELECT active_run, availability, offered,
			EXISTS(SELECT 1 FROM effect e JOIN command c ON c.id = e.command
				WHERE e.conversation = v.id AND e.generation = v.generation AND e.kind = 'prompt'
				AND e.state IN ('claimed','uncertain') AND e.stale = 0 AND c.resolution = ''
				AND (e.state = 'uncertain' OR c.reason = ?))
			FROM conversation v WHERE v.id = ?`, AwaitingAgent, conversation).Scan(&active, &availability, &offered, &unproven)
		if err != nil {
			return "", "", err
		}
		if unproven {
			return reasonDeliveryUnknown, "", nil
		}
		if active != "" {
			return reasonBusy, "", nil
		}
		// A desk draft disables Send while Queue stays available. A menu
		// or a missing writer can withhold both. Follow the actual offers,
		// never the displayed reason text.
		actions := decodeOffers(offered)
		send, declared := actions["send"]
		if availability != "online" || !actions["queue"].Available || (declared && !send.Available) {
			return reasonInputUnavailable, "", nil
		}
	}
	return "", "", nil
}

const reasonOffline = "offline"

// nowBlock says why a "now" send cannot go at the next selection of its
// conversation: a pending request, an agent that is offline, other input in
// flight whose evidence it could be confused with, or another "now" send
// waiting ahead of it. self is the effect being checked, or empty for a
// send not yet accepted. A "now" send that cannot go is refused or
// withdrawn, never kept for later.
func (tx *wtx) nowBlock(conversation, self string) (string, error) {
	hold, _, err := tx.promptHold(conversation, "now")
	if err != nil || hold != "" {
		return hold, err
	}
	var offline, busy bool
	err = tx.row(`SELECT availability = 'offline',
		EXISTS(SELECT 1 FROM effect WHERE conversation = v.id AND state = 'claimed')
		OR EXISTS(SELECT 1 FROM effect WHERE conversation = v.id AND state = 'queued' AND kind = 'prompt'
			AND mode = 'now' AND id <> ? AND seq < COALESCE((SELECT seq FROM effect WHERE id = ?), 1 << 62))
		FROM conversation v WHERE id = ?`, self, self, conversation).Scan(&offline, &busy)
	switch {
	case err != nil:
		return "", err
	case offline:
		return reasonOffline, nil
	case busy:
		return reasonBusy, nil
	}
	return "", nil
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
	var hold, blocking string
	checked := false
	for _, h := range all {
		if h.mode == "now" {
			reason, err := tx.nowBlock(conversation, h.id)
			if err != nil {
				return err
			}
			if reason != "" {
				if err := tx.withdrawEffect(h.id, reason); err != nil {
					return err
				}
			}
			continue
		}
		if !checked {
			hold, blocking, err = tx.promptHold(conversation, h.mode)
			if err != nil {
				return err
			}
			checked = true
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

func (tx *wtx) nextPosition(conversation, id string, at int64) (int64, error) {
	var position int64
	if err := tx.row(`UPDATE conversation SET next_position = next_position + 1, latest_message = ?,
 updated_at = MAX(updated_at, ?), rev = rev + 1 WHERE id = ? RETURNING next_position - 1`, id, at, conversation).Scan(&position); err != nil {
		return 0, err
	}
	tx.touch(kindConversation, conversation)
	return position, nil
}
