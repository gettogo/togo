package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"strconv"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/inspection"
	"github.com/gettogo/togo/helper/internal/wire/workspace"
)

// This file is the only place that knows the wire records. The rest of the
// package works on its own rows, so a change to the stream's shapes stays
// here.

// ConversationUpdate is what a source or the host knows about a
// conversation. A conversation it names for the first time is created.
type ConversationUpdate struct {
	ProjectName                                                         string
	ProjectID, Title, Agent, Route, Generation, Availability, SessionID string
	Status                                                              *harness.StatusBlock
	// TitleFrom says where Title comes from: TitleGiven, TitleAgent,
	// TitlePrompt, or "" for the session's default name. A title never
	// replaces one from a higher kind, and a prompt's subject is set once.
	TitleFrom string
	// TitleDropped: the agent took back its own title, so a stored one of
	// that kind gives way to Title. A name a person gave still stands.
	TitleDropped bool
	// Subject is what the first prompt read of the conversation is about;
	// SubjectFirst says it was read from the beginning of its history. The
	// store sets a subject once, replaces one that is not the first only
	// with the first, and that never. It is the title of its kind
	// (TitlePrompt) whenever that kind shows.
	Subject      string
	SubjectFirst bool
	// Native is the agent's own name for the conversation. It may come
	// later than the conversation, which then takes it; if an older
	// conversation already has it, the two are merged into the older one.
	Native string
	// Actions declares, for send, queue, answer and stop, whether the
	// agent's adapter can do it now and why not. Nil keeps what was
	// declared before; a conversation never declared offers nothing.
	Actions map[string]Offer
	// History says how far the conversation's history is read: loading,
	// complete, partial, or unavailable with HistoryReason. Empty keeps
	// what was said before.
	History, HistoryReason string
	// Adopts names the generation a process was recorded under before it
	// was identified. When it is the stored one, a new Generation is that
	// same process named: its runs and requests move to Generation and go
	// on, where any other change of generation ends them.
	Adopts string
	// Waiting shows or takes away the note that messages wait; nil keeps
	// what the conversation has.
	Waiting *WaitingNote
}

// Where a conversation's title comes from, highest first.
const (
	TitleGiven  = "given"  // a name a person gave the session
	TitleAgent  = "agent"  // the agent's own title for the conversation
	TitlePrompt = "prompt" // what the conversation's first prompt is about
)

// HistoryCut is the reason a history is unavailable when it stopped
// loading before all of it was read: nobody reads it any more.
const HistoryCut = "the earlier messages stopped loading before all of them were read"

// Offer is one action as a source declares it.
type Offer struct {
	Available bool   `json:"available"`
	Reason    string `json:"reason,omitempty"`
}

// SourceMessage is one entry read from an agent's transcript or stream.
// Key is the source's own stable ID for it; a later reading with the same
// key replaces the entry instead of adding one.
type SourceMessage struct {
	Key, Author, RunNative, RequestNative, State string
	Body                                         string
	Item                                         *harness.Item
	At                                           time.Time
}

// RequestUpdate opens or closes a question or approval. Native IDs are
// only unique within a run, so a request is always named with its run.
type RequestUpdate struct {
	// Only a live source can distinguish separate asks with an identical
	// native ID. A transcript's display timestamp cannot reopen one.
	Occurrence                                           string
	RunNative, Native, Question, ResponseMode, ExpiresAt string
	Action                                               workspace.Action
	Choices                                              []workspace.Choice
	// Unanswerable is why an open request cannot be answered from here.
	Unanswerable string
	// Form holds the full ask. Choices keeps the first question for
	// clients that did not negotiate forms.
	Form *workspace.Form
	// Picks are the only choices the route to the agent takes, when it takes
	// less than the question allows.
	Picks []string
	// Answers is set only for a complete, unambiguous closure. An empty
	// submission is distinct from a closure with no evidence.
	Answers *[]workspace.FieldAnswer
	// State is open, answered, cancelled or expired. Decision (allowed,
	// denied or answered) and ChoiceID say how an answered request ended,
	// each only when the agent's record says so, and Position where the
	// closure appears in the reading's source.
	State, Decision, ChoiceID string
	Position                  int64
	// MovedFrom names the run an open request belonged to before, when it
	// is still the same question to the person, so it keeps its id. It
	// must come no later than the reading that ends that run.
	MovedFrom string
	// Session and Start name the session and its start the ask belongs
	// to, as RunUpdate's do; a new occurrence takes them anew.
	Session string
	Start   int
}

// The values sources may report for enumerated fields, as the stream
// defines them. A reading with any other value is refused whole.
var (
	requestStates  = []string{"open", "claimed", "answered", "expired", "cancelled", "uncertain"}
	decisions      = []string{"allowed", "denied", "answered"}
	responseModes  = []string{"live", "message", "terminal"}
	messageStates  = []string{"queued", "streaming", "complete", "withdrawn", "interrupted", "uncertain"}
	runPhases      = []string{"starting", "running", "waiting", "stopping", "completed", "stopped", "failed", "unknown"}
	availabilities = []string{"online", "offline", "ended", "unknown"}
	histories      = []string{"loading", "complete", "partial", "unavailable"}
)

// IntentFrom turns a wire command into the intent for Accept. It checks
// shape only; Accept checks everything that depends on stored state.
func IntentFrom(c workspace.Command) (Intent, error) {
	text := func(p *string) string {
		if p == nil {
			return ""
		}
		return *p
	}
	ids := func(p *[]string) []string {
		if p == nil || len(*p) == 0 {
			return nil
		}
		return *p
	}
	var in Intent
	switch c.Op {
	case "start":
		in = Start{ProjectID: c.ProjectID, Agent: c.Agent, Route: c.Route}
	case "draft.put":
		if c.Text == nil {
			return nil, invalid("draft.put needs text")
		}
		in = DraftPut{ConversationID: c.ConversationID, Generation: c.Generation, DraftRev: c.DraftRev,
			Text: *c.Text, ReplyTo: c.ReplyTo, AttachmentIDs: ids(c.AttachmentIDs)}
	case "send":
		s := Send{ConversationID: c.ConversationID, Generation: c.Generation, Mode: c.Mode, DraftRev: c.DraftRev}
		if c.Content != nil {
			s.Content = &Content{Text: c.Content.Text, ReplyTo: c.Content.ReplyTo, AttachmentIDs: ids(c.Content.AttachmentIDs)}
		}
		in = s
	case "answer":
		in = Answer{ConversationID: c.ConversationID, Generation: c.Generation, RunID: c.RunID, RequestID: c.RequestID,
			RequestRev: c.RequestRev, ChoiceID: c.ChoiceID, Text: text(c.Text), Answers: c.Answers}
	case "delivery.resolve":
		in = Resolve{ConversationID: c.ConversationID, Generation: c.Generation, OriginalCommandID: c.OriginalCommandID,
			ReceiptRev: c.ReceiptRev, Decision: c.Decision, RunID: c.RunID, RequestID: c.RequestID,
			RequestRev: c.RequestRev, ChoiceID: c.ChoiceID, Form: c.Form}
	case "stop":
		in = Stop{ConversationID: c.ConversationID, Generation: c.Generation, RunID: c.RunID, RunRev: c.RunRev}
	case "read.advance":
		in = Advance{ConversationID: c.ConversationID, Generation: c.Generation, MessageID: c.MessageID}
	case "project.mark":
		in = SetMark{ProjectID: c.ProjectID, Mark: c.Mark, Tint: c.Tint}
	default:
		return nil, invalid("unknown operation")
	}
	return in, in.check()
}

func rev(n int64) string { return strconv.FormatInt(n, 10) }

func ms(n int64) time.Time { return time.UnixMilli(n).UTC() }

func loadReceipt(q querier, ctx context.Context, id string) (workspace.Receipt, error) {
	var r workspace.Receipt
	var n int64
	var hold, blocking string
	err := q.QueryRowContext(ctx, `SELECT c.id, c.state, c.reason, c.current_rev, c.conversation, c.generation, c.run,
		c.request, c.message, c.draft, c.replaces, c.resolution, c.resolution_command, c.rev,
		COALESCE(e.hold, ''), COALESCE(e.blocking, '')
		FROM command c LEFT JOIN effect e ON e.command = c.id WHERE c.id = ?`, id).Scan(&r.ID, &r.State, &r.Reason,
		&r.CurrentRev, &r.ConversationID, &r.Generation, &r.RunID, &r.RequestID, &r.MessageID, &r.DraftID,
		&r.OriginalCommandID, &r.Resolution, &r.ResolutionCommandID, &n, &hold, &blocking)
	if err == sql.ErrNoRows {
		return r, ErrNotFound
	}
	r.Kind, r.Rev = kindReceipt, rev(n)
	// Earlier stores called a successful terminal write applied/sent.
	// Replaying those IDs must not imply new evidence or schedule work.
	if r.State == stateApplied && r.Reason == "sent" && r.MessageID != "" {
		r.State, r.Reason = stateSettled, "sent_only"
	}
	if r.State == stateRefused && r.Reason == reasonMerged {
		if r.SupersededBy, err = currentOf(q, ctx, r.ConversationID); err != nil {
			return r, err
		}
	}
	if r.State == stateAccepted {
		r.HoldReason, r.BlockingRequestID = hold, blocking
	}
	return r, err
}

// loadItem reads the current complete record. A message body longer than
// inline bytes is replaced by a reference to read in pages.
func loadItem(q querier, ctx context.Context, kind, id string, inline int) (workspace.Item, error) {
	return loadProjectedItem(q, ctx, kind, id, inline, false, false)
}

// Snapshots and replay read the same projection before measuring records.
func loadProjectedItem(q querier, ctx context.Context, kind, id string, inline int, forms, place bool) (workspace.Item, error) {
	switch kind {
	case kindChange:
		return loadChange(q, ctx, id)
	case kindReceipt:
		r, err := loadReceipt(q, ctx, id)
		return &r, err
	case kindConversation:
		return loadProjectedConversation(q, ctx, id, forms)
	case kindDraft:
		var d workspace.Draft
		var n int64
		var attachments string
		err := q.QueryRowContext(ctx, `SELECT conversation, text, reply_to, attachments, rev FROM draft WHERE conversation = ?`, id).
			Scan(&d.ConversationID, &d.Text, &d.ReplyTo, &attachments, &n)
		d.Identity = workspace.Identity{Kind: kindDraft, ID: id, Rev: rev(n)}
		d.AttachmentIDs = idList(attachments)
		return &d, notFound(err)
	case kindRun:
		var r workspace.Run
		var n, started, ended int64
		err := q.QueryRowContext(ctx, `SELECT conversation, generation, phase, cause, reason, started_at, ended_at, rev
			FROM run WHERE id = ?`, id).Scan(&r.ConversationID, &r.Generation, &r.Phase, &r.CauseMessageID, &r.Reason,
			&started, &ended, &n)
		r.Identity = workspace.Identity{Kind: kindRun, ID: id, Rev: rev(n)}
		r.StartedAt = ms(started)
		if ended != 0 {
			t := ms(ended)
			r.EndedAt = &t
		}
		return &r, notFound(err)
	case kindRequest:
		row, err := scanRequest(q.QueryRowContext(ctx, `SELECT `+requestCols+` FROM request WHERE id = ?`, id))
		if err != nil {
			return nil, err
		}
		r := workspace.Request{Identity: workspace.Identity{Kind: kindRequest, ID: id, Rev: rev(row.Rev)},
			ConversationID: row.Conversation, Generation: row.Generation, RunID: row.Run, Question: row.Question,
			State: row.State, ResponseMode: row.Mode, ExpiresAt: row.Expires, CommandID: row.Command}
		if forms && row.State == "open" {
			r.Unanswerable = row.Unanswerable
		}
		if row.Decision != "" {
			r.Outcome = &workspace.Outcome{Decision: row.Decision, ChoiceID: row.Choice}
		}
		if err := json.Unmarshal([]byte(row.Action), &r.Action); err != nil {
			return nil, err
		}
		unseen, why := !place && r.Action.Place.Unseen(r.Action.Elsewhere), notShown
		if r.Action.Elsewhere {
			why = inspection.NotShownPlace
		}
		if !place {
			r.Action = r.Action.WithoutPlace()
		}
		r.Action.Elsewhere = false
		unseen = unseen && r.State == "open" && r.ResponseMode == "live"
		if unseen && row.Form != "" {
			// An answer to a form is never only a deny.
			if r.ResponseMode = "terminal"; forms {
				r.Unanswerable = why
			}
		}
		if row.Form != "" {
			if forms {
				if r.Outcome != nil {
					r.Outcome.ChoiceID = ""
				}
				r.Form = &workspace.Form{}
				if err := json.Unmarshal([]byte(row.Form), r.Form); err != nil {
					return nil, err
				}
				if ids := row.picks(); ids != nil {
					r.Form = r.Form.OnePick(ids)
				}
				return &r, nil
			}
			if picks := row.legacyPicks(); len(picks) > 0 {
				r.Choices = withoutNewFields(row.pickable(picks))
				return &r, nil
			}
			r.ResponseMode = "terminal"
		}
		if err := json.Unmarshal([]byte(row.Choices), &r.Choices); err != nil {
			return nil, err
		}
		// First what the route takes: when nothing of that is left to offer,
		// the terminal's own choice stands, which is none of the picks.
		r.Choices = row.pickable(r.Choices)
		if unseen && row.Form == "" {
			if r.Choices = r.Action.Offered(r.Choices); len(r.Choices) == 0 {
				r.Choices, r.ResponseMode = []workspace.Choice{TerminalChoice}, "terminal"
				if forms {
					r.Unanswerable = why
				}
			}
		}
		if !forms {
			r.Choices = withoutNewFields(r.Choices)
		}
		return &r, nil
	case kindMessage:
		return loadMessage(q, ctx, id, inline, place)
	}
	return nil, invalid("record kind")
}

// withoutNewFields is choices for a reader that did not agree to forms.v1:
// it refuses a record with a field it does not know.
func withoutNewFields(choices []workspace.Choice) []workspace.Choice {
	for i := range choices {
		choices[i].Role, choices[i].Detail = "", ""
	}
	return choices
}

func notFound(err error) error {
	if err == sql.ErrNoRows {
		return ErrNotFound
	}
	return err
}

func idList(s string) *[]string {
	if s == "" {
		return nil
	}
	ids := splitIDs(s)
	return &ids
}

func loadConversation(q querier, ctx context.Context, id string) (workspace.Item, error) {
	return loadProjectedConversation(q, ctx, id, false)
}

func loadProjectedConversation(q querier, ctx context.Context, id string, forms bool) (workspace.Item, error) {
	var c workspace.Conversation
	var n, updated int64
	var status, offered, superseded, mark, tint string
	var answerable, held bool
	err := q.QueryRowContext(ctx, `SELECT v.project, COALESCE((SELECT name FROM project_name WHERE project = v.project), ''),
		COALESCE(m.mark, ''), COALESCE(m.tint, ''),
		title, agent, route, generation, availability, session, status,
		active_run, latest_message, read_through, updated_at, rev, offered, superseded_by, history, history_reason,
		EXISTS(SELECT 1 FROM request WHERE conversation = v.id AND state = 'open'
			AND mode <> 'terminal' AND (form = '' OR (? AND mode = 'live'))),
		EXISTS(SELECT 1 FROM request WHERE conversation = v.id AND state IN `+pendingRequest+`)
		FROM conversation v LEFT JOIN project_mark m ON m.project = v.project WHERE id = ?`, forms, id).Scan(&c.ProjectID, &c.ProjectName, &mark, &tint, &c.Title, &c.Agent, &c.Route, &c.Generation,
		&c.Availability, &c.SessionID, &status, &c.ActiveRunID, &c.LatestMessageID, &c.ReadThroughID, &updated, &n, &offered, &superseded, &c.History, &c.HistoryReason,
		&answerable, &held)
	if err != nil {
		return nil, notFound(err)
	}
	c.Identity = workspace.Identity{Kind: kindConversation, ID: id, Rev: rev(n)}
	c.UpdatedAt = ms(updated)
	c.SupersededBy = superseded
	c.ProjectMark = projectMark(mark, tint)
	// What the conversation offers is what its source declared, only while
	// the agent is online, and only what its state allows now.
	offers := decodeOffers(offered)
	c.Actions = []string{}
	if c.Availability == "online" {
		if !forms && held && !answerable && offers["answer"].Available {
			answerable, err = legacyFormOpen(q, ctx, id)
			if err != nil {
				return nil, err
			}
		}
		for _, a := range []struct {
			name string
			now  bool
		}{{"queue", true}, {"send", !held}, {"answer", answerable}, {"stop", c.ActiveRunID != ""}} {
			if a.now && offers[a.name].Available {
				c.Actions = append(c.Actions, a.name)
			}
		}
	}
	if status != "" {
		c.Status = &harness.StatusBlock{}
		if err := json.Unmarshal([]byte(status), c.Status); err != nil {
			return nil, err
		}
	}
	return &c, nil
}

func loadMessage(q querier, ctx context.Context, id string, inline int, place bool) (workspace.Item, error) {
	var m workspace.Message
	var n, position, at int64
	var body, item, attachments string
	// A retry shares the original message. Only the command that owns a
	// withdrawn prompt can explain why it was withdrawn.
	err := q.QueryRowContext(ctx, `SELECT m.conversation, m.position, m.author, m.body, m.item, m.request, m.state,
		m.run, m.command, m.attachments, m.at, m.rev, COALESCE(c.reason, '')
		FROM message m LEFT JOIN command c ON m.author = 'user' AND m.state = 'withdrawn'
		AND c.id = m.command AND c.message = m.id AND c.state = 'withdrawn'
		WHERE m.id = ?`, id).Scan(&m.ConversationID, &position, &m.Author, &body,
		&item, &m.RequestID, &m.State, &m.RunID, &m.CommandID, &attachments, &at, &n, &m.Reason)
	if err != nil {
		return nil, notFound(err)
	}
	m.Identity = workspace.Identity{Kind: kindMessage, ID: id, Rev: rev(n)}
	m.Position = workspace.Position(strconv.FormatInt(position, 10))
	m.At = ms(at)
	m.AttachmentIDs = idList(attachments)
	switch {
	case item != "":
		m.Item = &harness.Item{}
		if err := json.Unmarshal([]byte(item), m.Item); err != nil {
			return nil, err
		}
		if t := m.Item.Tool; t != nil && !place {
			// A reader refuses a record with a field it does not know.
			t.Cwd, t.Env, t.PlaceCut = "", nil, false
		}
	case len(body) > inline:
		m.BodyRef = id
	default:
		m.Body = &body
	}
	return &m, nil
}

func encodeItem(item *harness.Item) (string, error) {
	if item == nil {
		return "", nil
	}
	b, err := json.Marshal(item)
	return string(b), err
}

func encodeJSON(v any) (string, error) {
	if v == nil {
		return "", nil
	}
	b, err := json.Marshal(v)
	return string(b), err
}

func decodeOffers(s string) map[string]Offer {
	offers := map[string]Offer{}
	if s != "" {
		// A damaged entry offers nothing rather than everything.
		if json.Unmarshal([]byte(s), &offers) != nil {
			return map[string]Offer{}
		}
	}
	return offers
}
