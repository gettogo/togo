package store

import (
	"context"
	"database/sql"
	"slices"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
)

// Reading is one pass over a conversation's source: what was read between
// From and To, committed together with any proof it carries. A reading
// without a Feed comes from the host itself (availability, generation) and
// can prove nothing.
type Reading struct {
	ConversationID string
	Conversation   *ConversationUpdate
	// Feed names the source within the conversation, Identity the file or
	// stream behind it. A reading must start where the last one for the
	// same identity ended; a new identity starts at 0.
	Feed, Identity string
	From, To       int64
	Runs           []RunUpdate
	Requests       []RequestUpdate
	Evidence       []Evidence
	Messages       []SourceMessage
}

// RunUpdate reports a run by the source's own ID. A run with no end time
// is the conversation's active run.
type RunUpdate struct {
	Native, Phase, Reason string
	StartedAt, EndedAt    time.Time
}

// Evidence says the agent took a prompt in: at Position in this reading's
// source, under the same correlation the dispatcher gave when it claimed.
// MessageKey, when set, is the source entry that shows the prompt.
type Evidence struct {
	Correlation string
	Position    int64
	MessageKey  string
}

// RecordReading commits a reading as one transaction: the new source
// position, its records and every effect it settles, then one event batch.
// A reading that does not continue the recorded position is refused with
// ErrStaleReading and changes nothing.
func (s *Store) RecordReading(ctx context.Context, r Reading) error {
	if err := r.check(); err != nil {
		return err
	}
	return s.write(ctx, func(tx *wtx) error {
		if r.Conversation != nil {
			if err := tx.upsertConversation(r.ConversationID, *r.Conversation); err != nil {
				return err
			}
		}
		var generation string
		if err := tx.row(`SELECT generation FROM conversation WHERE id = ?`, r.ConversationID).Scan(&generation); err != nil {
			return notFound(err)
		}
		if r.Feed != "" {
			if err := tx.advanceSource(r); err != nil {
				return err
			}
		}
		step("proof.source")
		changed := false
		for _, u := range r.Runs {
			if err := tx.upsertRun(r.ConversationID, generation, u); err != nil {
				return err
			}
			changed = true
		}
		for _, u := range r.Requests {
			if err := tx.upsertRequest(r, generation, u); err != nil {
				return err
			}
			changed = true
		}
		step("proof.records")
		if c := r.Conversation; c != nil && c.Availability != "" && !slices.Contains(availabilities, c.Availability) {
			return invalid("conversation availability")
		}
		for _, ev := range r.Evidence {
			if err := tx.proveInput(r, generation, ev); err != nil {
				return err
			}
		}
		step("proof.settled")
		for _, m := range r.Messages {
			if err := tx.upsertMessage(r.ConversationID, m); err != nil {
				return err
			}
		}
		if changed {
			if _, err := tx.exec(`UPDATE conversation SET rev = rev + 1 WHERE id = ?`, r.ConversationID); err != nil {
				return err
			}
			tx.touch(kindConversation, r.ConversationID)
		}
		return tx.refreshHolds(r.ConversationID)
	})
}

// check bounds what a source may hand in. The engine already clips to
// these limits; anything larger is a producer fault, refused whole rather
// than clipped here without anyone knowing.
func (r Reading) check() error {
	if r.ConversationID == "" {
		return invalid("reading needs a conversation")
	}
	if r.Feed != "" && (r.Identity == "" || r.From < 0 || r.To < r.From) {
		return invalid("reading needs a source identity and a forward range")
	}
	if r.Feed == "" && (len(r.Evidence) > 0 || len(r.Messages) > 0) {
		return invalid("only a source reading carries messages or evidence")
	}
	for _, m := range r.Messages {
		if m.Key == "" || m.Author == "" || !slices.Contains(messageStates, m.State) || (m.Item == nil) == (m.Body == "") {
			return invalid("source message needs a key, author, state and exactly one of body or item")
		}
		if len(m.Body) > harness.MaxItemText {
			return invalid("source message body is over the item text limit")
		}
	}
	for _, u := range r.Requests {
		if u.RunNative == "" || u.Native == "" || !slices.Contains([]string{"open", "answered", "expired", "cancelled"}, u.State) {
			return invalid("request update needs a run, a native ID and a known state")
		}
		if u.State == "open" && !slices.Contains(responseModes, u.ResponseMode) {
			return invalid("an open request needs a known response mode")
		}
	}
	for _, u := range r.Runs {
		if u.Native == "" || !slices.Contains(runPhases, u.Phase) || u.StartedAt.IsZero() {
			return invalid("run update needs a native ID, a known phase and a start time")
		}
	}
	for _, ev := range r.Evidence {
		if ev.Correlation == "" || ev.Position <= 0 {
			return invalid("evidence needs a correlation and a position")
		}
	}
	return nil
}

// advanceSource compares and sets the source position, so two readers of
// one source, or a reading replayed after a crash, cannot both commit.
func (tx *wtx) advanceSource(r Reading) error {
	var identity string
	var position int64
	err := tx.row(`SELECT identity, position FROM source WHERE conversation = ? AND feed = ?`, r.ConversationID, r.Feed).
		Scan(&identity, &position)
	switch {
	case err == sql.ErrNoRows:
	case err != nil:
		return err
	case identity == r.Identity && position != r.From:
		return ErrStaleReading
	case identity != r.Identity && r.From != 0:
		return ErrStaleReading
	}
	_, err = tx.exec(`INSERT INTO source(conversation, feed, identity, position) VALUES(?, ?, ?, ?)
		ON CONFLICT(conversation, feed) DO UPDATE SET identity = excluded.identity, position = excluded.position`,
		r.ConversationID, r.Feed, r.Identity, r.To)
	return err
}

// upsertConversation creates a conversation the first time it is named.
// A new generation means a new agent process: nothing queued for the old
// one may reach it, a claim on the old one may have been typed, and
// requests of the old one can no longer be answered.
func (tx *wtx) upsertConversation(id string, u ConversationUpdate) error {
	status, err := encodeJSON(u.Status)
	if err != nil {
		return err
	}
	var generation string
	err = tx.row(`SELECT generation FROM conversation WHERE id = ?`, id).Scan(&generation)
	if err == sql.ErrNoRows {
		if u.ProjectID == "" || u.Agent == "" || u.Generation == "" || u.Availability == "" || (u.Route != "terminal" && u.Route != "direct") {
			return invalid("a new conversation needs project, agent, route, generation and availability")
		}
		if _, err := tx.exec(`INSERT INTO conversation(id, project, title, agent, route, generation, availability, session,
			status, updated_at, rev) VALUES(?,?,?,?,?,?,?,?,?,?,1)`, id, u.ProjectID, u.Title, u.Agent, u.Route,
			u.Generation, u.Availability, u.SessionID, status, tx.now()); err != nil {
			return err
		}
		if _, err := tx.exec(`INSERT INTO draft(conversation, text, rev) VALUES(?, '', 1)`, id); err != nil {
			return err
		}
		tx.touch(kindConversation, id)
		tx.touch(kindDraft, id)
		return nil
	}
	if err != nil {
		return err
	}
	if u.Generation != "" && u.Generation != generation {
		if err := tx.endGeneration(id, generation); err != nil {
			return err
		}
	}
	n, err := tx.exec(`UPDATE conversation SET
		title = CASE WHEN ? <> '' THEN ? ELSE title END,
		generation = CASE WHEN ? <> '' THEN ? ELSE generation END,
		availability = CASE WHEN ? <> '' THEN ? ELSE availability END,
		session = CASE WHEN ? <> '' THEN ? ELSE session END,
		status = CASE WHEN ? <> '' THEN ? ELSE status END,
		active_run = CASE WHEN ? <> '' AND ? <> generation THEN '' ELSE active_run END,
		rev = rev + 1
		WHERE id = ? AND (? NOT IN ('', title) OR ? NOT IN ('', generation) OR ? NOT IN ('', availability)
			OR ? NOT IN ('', session) OR ? NOT IN ('', status))`,
		u.Title, u.Title, u.Generation, u.Generation, u.Availability, u.Availability, u.SessionID, u.SessionID,
		status, status, u.Generation, u.Generation, id, u.Title, u.Generation, u.Availability, u.SessionID, status)
	if n > 0 {
		tx.touch(kindConversation, id)
	}
	return err
}

func (tx *wtx) endGeneration(conversation, old string) error {
	queued, err := tx.effectIDs(`conversation = ? AND generation = ? AND state = 'queued'`, conversation, old)
	if err != nil {
		return err
	}
	for _, id := range queued {
		if err := tx.withdrawEffect(id, reasonGeneration); err != nil {
			return err
		}
	}
	claimed, err := tx.effectIDs(`conversation = ? AND generation = ? AND state = 'claimed'`, conversation, old)
	if err != nil {
		return err
	}
	for _, id := range claimed {
		if err := tx.markUncertain(id, reasonDeliveryUnknown); err != nil {
			return err
		}
	}
	ids, err := tx.strings(`SELECT id FROM request WHERE conversation = ? AND generation = ? AND state IN `+pendingRequest, conversation, old)
	if err != nil {
		return err
	}
	for _, id := range ids {
		var command string
		if err := tx.row(`SELECT command FROM request WHERE id = ?`, id).Scan(&command); err != nil {
			return err
		}
		if err := tx.setRequestState(id, "cancelled", command); err != nil {
			return err
		}
	}
	ended, err := tx.exec(`UPDATE run SET ended_at = ?, rev = rev + 1 WHERE conversation = ? AND generation = ? AND ended_at = 0`,
		tx.now(), conversation, old)
	if ended > 0 {
		runs, err := tx.strings(`SELECT id FROM run WHERE conversation = ? AND generation = ?`, conversation, old)
		if err != nil {
			return err
		}
		for _, id := range runs {
			tx.touch(kindRun, id)
		}
	}
	return err
}

func (tx *wtx) runID(conversation, native string) (string, error) {
	var id string
	err := tx.row(`SELECT id FROM run WHERE conversation = ? AND native = ?`, conversation, native).Scan(&id)
	return id, notFound(err)
}

func (tx *wtx) upsertRun(conversation, generation string, u RunUpdate) error {
	var ended int64
	if !u.EndedAt.IsZero() {
		ended = u.EndedAt.UnixMilli()
	}
	id, err := tx.runID(conversation, u.Native)
	if err == ErrNotFound {
		id = tx.s.opts.NewID()
		_, err = tx.exec(`INSERT INTO run(id, conversation, native, generation, phase, reason, started_at, ended_at, rev)
			VALUES(?,?,?,?,?,?,?,?,1)`, id, conversation, u.Native, generation, u.Phase, u.Reason, u.StartedAt.UnixMilli(), ended)
	} else if err == nil {
		_, err = tx.exec(`UPDATE run SET phase = ?, reason = ?, ended_at = ?, rev = rev + 1 WHERE id = ?`, u.Phase, u.Reason, ended, id)
	}
	if err != nil {
		return err
	}
	tx.touch(kindRun, id)
	if ended == 0 {
		_, err = tx.exec(`UPDATE conversation SET active_run = ? WHERE id = ?`, id, conversation)
	} else {
		_, err = tx.exec(`UPDATE conversation SET active_run = '' WHERE id = ? AND active_run = ?`, conversation, id)
	}
	return err
}
