package store

import (
	"cmp"
	"context"
	"database/sql"
	"slices"
	"strings"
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
	// same identity ended. The first reading of a feed starts at 0, and so
	// does the first reading of a new identity, which must name the
	// identity it Replaces.
	Feed, Identity, Replaces string
	From, To                 int64
	Runs                     []RunUpdate
	Requests                 []RequestUpdate
	Evidence                 []Evidence
	Messages                 []SourceMessage
	// Routed, when set, is given the id the reading was recorded under once
	// it is committed: another one when the store merged the conversation
	// into an older one of its name, or split it off for a process that
	// ended (route). The writer goes on under that id.
	Routed *string
}

// RunUpdate reports a run by the source's own ID. A run with no end time
// is the conversation's active run.
type RunUpdate struct {
	Native, Phase, Reason string
	StartedAt, EndedAt    time.Time
}

// Evidence says the agent took input in: at Position in this reading's
// source, after From and at or before To, under the same correlation the
// dispatcher gave when it claimed. MessageKey, when set, is the source
// entry that shows the prompt. A reply to a question also names the run,
// request and choice it answers; evidence without them proves only prompts.
type Evidence struct {
	Correlation                        string
	Position                           int64
	MessageKey                         string
	RunNative, RequestNative, ChoiceID string
}

// RecordReading commits a reading as one transaction: the new source
// position, its records and every effect it settles, then one event batch.
// A reading that does not continue the recorded position is refused with
// ErrStaleReading and changes nothing.
func (s *Store) RecordReading(ctx context.Context, r Reading) error {
	if err := r.check(); err != nil {
		return err
	}
	err := s.write(ctx, func(tx *wtx) error {
		if err := tx.route(&r); err != nil {
			return err
		}
		if r.Conversation != nil && r.Conversation.Departs {
			return tx.depart(r.ConversationID, r.Conversation.SessionID)
		}
		if r.Conversation != nil {
			if err := tx.makeRoom(r.ConversationID, *r.Conversation); err != nil {
				return err
			}
			if err := tx.upsertConversation(r, *r.Conversation); err != nil {
				return err
			}
			if r.Conversation.Native != "" {
				winner, err := tx.nameConversation(r.ConversationID, r.Conversation.Native)
				if err != nil {
					return err
				}
				r.ConversationID = winner
			}
		}
		var generation, availability string
		if err := tx.row(`SELECT generation, availability FROM conversation WHERE id = ?`, r.ConversationID).
			Scan(&generation, &availability); err != nil {
			return notFound(err)
		}
		if availability == "online" {
			if err := tx.settleStarts(r.ConversationID, generation); err != nil {
				return err
			}
		}
		if r.Feed != "" {
			if err := tx.advanceSource(r); err != nil {
				return err
			}
		}
		step("proof.source")
		// A reading is one observation, so its parts are applied in an order
		// of their own and not the order they came in: runs that start
		// before runs that end, openings before closures, proof before the
		// cleanup a run's end brings, which would otherwise erase it.
		for _, u := range runsInOrder(r.Runs) {
			id, end, err := tx.upsertRun(r, generation, u)
			if err != nil {
				return err
			}
			if end {
				tx.ending = append(tx.ending, id)
			}
		}
		// Renew before closure or proof in the same observation.
		for _, m := range r.Messages {
			if err := tx.askedAgain(r, generation, m); err != nil {
				return err
			}
		}
		for _, u := range requestsInOrder(r.Requests) {
			if err := tx.upsertRequest(r, generation, u); err != nil {
				return err
			}
		}
		step("proof.records")
		for _, ev := range r.Evidence {
			if err := tx.proveInput(r, generation, ev); err != nil {
				return err
			}
		}
		step("proof.settled")
		for _, run := range tx.ending {
			if err := tx.runEnded(r, generation, run); err != nil {
				return err
			}
		}
		for _, m := range r.Messages {
			if err := tx.upsertMessage(r.ConversationID, generation, m); err != nil {
				return err
			}
		}
		if err := tx.showWaitingRun(r.ConversationID); err != nil {
			return err
		}
		return tx.refreshHolds(r.ConversationID)
	})
	if err == nil && r.Routed != nil {
		*r.Routed = r.ConversationID
	}
	return err
}

// check bounds what a source may hand in. The engine already clips to
// these limits; anything larger is a producer fault, refused whole rather
// than clipped here without anyone knowing.
func (r Reading) check() error {
	if r.ConversationID == "" {
		return invalid("reading needs a conversation")
	}
	if c := r.Conversation; c != nil && c.Departs && (c.SessionID == "" || r.Feed != "" || len(r.Runs) > 0 ||
		len(r.Requests) > 0 || len(r.Evidence) > 0 || len(r.Messages) > 0) {
		return invalid("a departure names its session and carries nothing else")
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
		if u.MovedFrom != "" && (u.State != "open" || u.MovedFrom == u.RunNative) {
			return invalid("only an open request moves, and to another run")
		}
		if err := u.checkForm(); err != nil {
			return err
		}
		if u.State == "open" && !slices.Contains(responseModes, u.ResponseMode) {
			return invalid("an open request needs a known response mode")
		}
		if (u.Decision != "" || u.ChoiceID != "") && u.State != "answered" || u.Decision != "" && !slices.Contains(decisions, u.Decision) {
			return invalid("only an answered request carries a known decision or a choice")
		}
	}
	for _, u := range r.Runs {
		if u.Native == "" || !slices.Contains(runPhases, u.Phase) || u.StartedAt.IsZero() {
			return invalid("run update needs a native ID, a known phase and a start time")
		}
	}
	if c := r.Conversation; c != nil && c.Availability != "" && !slices.Contains(availabilities, c.Availability) {
		return invalid("conversation availability")
	}
	if c := r.Conversation; c != nil && c.History != "" &&
		(!slices.Contains(histories, c.History) || (c.History == "unavailable") != (c.HistoryReason != "")) {
		return invalid("conversation history: a known state, with a reason exactly when unavailable")
	}
	within := func(p int64) bool { return r.From < p && p <= r.To }
	for _, ev := range r.Evidence {
		if ev.Correlation == "" || !within(ev.Position) {
			return invalid("evidence needs a correlation and a position inside the reading")
		}
		if ev.RequestNative != "" && (ev.RunNative == "" || ev.ChoiceID == "") {
			return invalid("evidence for a reply names its run, request and choice")
		}
	}
	for _, u := range r.Requests {
		if u.Position != 0 && (r.Feed == "" || !within(u.Position)) {
			return invalid("a request closure's position must lie inside the reading")
		}
	}
	return nil
}

// advanceSource compares and sets the source identity and position, so two
// readers of one source, a reading replayed after a crash, or a reader still
// on an old file cannot both commit.
func (tx *wtx) advanceSource(r Reading) error {
	var identity string
	var position int64
	err := tx.row(`SELECT identity, position FROM source WHERE conversation = ? AND feed = ?`, r.ConversationID, r.Feed).
		Scan(&identity, &position)
	switch {
	case err == sql.ErrNoRows:
		if r.From != 0 || r.Replaces != "" {
			return ErrStaleReading
		}
	case err != nil:
		return err
	case identity == r.Identity && position != r.From:
		return ErrStaleReading
	case identity != r.Identity && (r.From != 0 || r.Replaces != identity):
		return ErrStaleReading
	}
	_, err = tx.exec(`INSERT INTO source(conversation, feed, identity, position, generation, serial)
		VALUES(?, ?, ?, ?, (SELECT generation FROM conversation WHERE id = ?), (SELECT COALESCE(MAX(serial), 0) + 1 FROM source))
		ON CONFLICT(conversation, feed) DO UPDATE SET identity = excluded.identity, position = excluded.position,
			generation = excluded.generation, serial = excluded.serial`,
		r.ConversationID, r.Feed, r.Identity, r.To, r.ConversationID)
	return err
}

// runsInOrder puts runs still going before runs that ended, each by start
// time, so the active run is the newest one going, however the source
// listed them.
func runsInOrder(runs []RunUpdate) []RunUpdate {
	out := slices.Clone(runs)
	slices.SortStableFunc(out, func(a, b RunUpdate) int {
		if c := cmpBool(!a.EndedAt.IsZero(), !b.EndedAt.IsZero()); c != 0 {
			return c
		}
		if c := a.StartedAt.Compare(b.StartedAt); c != 0 {
			return c
		}
		return strings.Compare(a.Native, b.Native)
	})
	return out
}

// requestsInOrder puts moves first, then openings, then answers, then
// other closures,
// so a request opened and closed in one reading ends the same way
// whatever order they were listed in.
func requestsInOrder(requests []RequestUpdate) []RequestUpdate {
	rank := func(u RequestUpdate) int {
		switch {
		case u.MovedFrom != "":
			return -1
		}
		switch u.State {
		case "open":
			return 0
		case "answered":
			return 1
		}
		return 2
	}
	// Two closures of one request in one reading: the earlier in the source
	// decides, whatever order the reader listed them in.
	out := slices.Clone(requests)
	slices.SortStableFunc(out, func(a, b RequestUpdate) int {
		if d := rank(a) - rank(b); d != 0 {
			return d
		}
		return cmp.Compare(a.Position, b.Position)
	})
	return out
}

func cmpBool(a, b bool) int {
	switch {
	case a == b:
		return 0
	case a:
		return 1
	}
	return -1
}
