package workspace

import (
	"errors"
	"strconv"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/wire"
)

// Position stays a string in JSON, even beyond the exact range of a double.
type Position string

func (p Position) Number() (int64, error) {
	if len(p) > 0 && len(p) <= 19 && p[0] != '+' {
		if n, err := strconv.ParseInt(string(p), 10, 64); err == nil && n > 0 {
			return n, nil
		}
	}
	return 0, errors.New("invalid workspace message position")
}

// A revision belongs to this record alone. Compare it only for equality.
type Identity struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
	Rev  string `json:"rev"`
}

type Action struct {
	// SubjectKind describes a native permission. Kind stays question so
	// its answer takes the agent's route, never the terminal typing route.
	SubjectKind string `json:"subjectKind,omitempty"`
	Kind        string `json:"kind"`
	Target      string `json:"target"`
	Command     string `json:"command,omitempty"`
	// Source describes Command for a command and Target for other
	// inspected actions. Without it the text is a summary of unknown completeness.
	Source       string `json:"source,omitempty"`
	OmittedBytes int    `json:"omittedBytes,omitempty"`
	Redacted     bool   `json:"redacted,omitempty"`
	// OmittedUnknown says OmittedBytes is only a mark that something is
	// missing, not a size. Sent only on a stream with callplace.v1.
	OmittedUnknown bool `json:"omittedUnknown,omitempty"`
	// Place is where a command runs and what it sets, sent only on a
	// stream with callplace.v1.
	wire.Place
	// Elsewhere says that is not the conversation's own folder with
	// nothing set. The store keeps it, and never sends it.
	Elsewhere bool `json:"elsewhere,omitempty"`
}

type Choice struct {
	ID          string `json:"id"`
	Label       string `json:"label"`
	AcceptsText *bool  `json:"acceptsText,omitempty"`
	// Detail is what the agent says of the choice beside its label, such as
	// a saved rule that covers more than this request. Absent when it says
	// nothing, and from a stream without forms.v1.
	Detail string `json:"detail,omitempty"`
	// Role says what the choice does to a permission: RoleAllow, RoleDeny,
	// or RoleOther for one that may do either. Absent when the request
	// asks no permission, and from a stream without forms.v1.
	Role string `json:"role,omitempty"`
}

// The roles of a permission's choices.
const (
	RoleAllow = "allow"
	RoleDeny  = "deny"
	RoleOther = "other"
)

type Conversation struct {
	UpdatedAt time.Time            `json:"updatedAt"`
	Status    *harness.StatusBlock `json:"status,omitempty"`
	Identity
	ProjectID       string   `json:"projectId"`
	ProjectName     string   `json:"projectName,omitempty"`
	Title           string   `json:"title"`
	Agent           string   `json:"agent"`
	Route           string   `json:"route"`
	Generation      string   `json:"generation"`
	Availability    string   `json:"availability"`
	Actions         []string `json:"actions"`
	SessionID       string   `json:"sessionId,omitempty"`
	ActiveRunID     string   `json:"activeRunId,omitempty"`
	LatestMessageID string   `json:"latestMessageId,omitempty"`
	ReadThroughID   string   `json:"readThroughId,omitempty"`
	// SupersededBy names the conversation this one was merged into. The
	// record stays so a client holding its id can follow it; it offers
	// nothing, and a command naming it is refused with conversation_merged.
	SupersededBy string `json:"supersededBy,omitempty"`
	// History says how far the conversation's history is read: loading
	// while older entries are still being read, complete afterwards,
	// partial when all the helper reads is recorded and the agent's own
	// record holds older entries, or unavailable with HistoryReason.
	// Entries present while loading are a correct beginning, never the
	// newest ones. It may go back to loading when a source is found later.
	// Empty: not said.
	History       string `json:"history,omitempty"`
	HistoryReason string `json:"historyReason,omitempty"`
	// ProjectMark is the project's mark and colour, the same on every
	// device. Absent from older helpers; a client then shows a neutral mark.
	ProjectMark *ProjectMark `json:"projectMark,omitempty"`
}

// ProjectMark names one of the sixteen project marks and the mark whose
// colour it takes. Names, not colours: each client draws them for its theme.
type ProjectMark = wire.ProjectMark

type Draft struct {
	Identity
	ConversationID string    `json:"conversationId"`
	Text           string    `json:"text"`
	ReplyTo        string    `json:"replyTo,omitempty"`
	AttachmentIDs  *[]string `json:"attachmentIds,omitempty"`
}

type Message struct {
	At        time.Time     `json:"at"`
	Item      *harness.Item `json:"item,omitempty"`
	RequestID string        `json:"requestId,omitempty"`
	Identity
	ConversationID string    `json:"conversationId"`
	Position       Position  `json:"position"`
	Author         string    `json:"author"`
	Body           *string   `json:"body,omitempty"`
	BodyRef        string    `json:"bodyRef,omitempty"`
	State          string    `json:"state"`
	Reason         string    `json:"reason,omitempty"`
	RunID          string    `json:"runId,omitempty"`
	CommandID      string    `json:"commandId,omitempty"`
	AttachmentIDs  *[]string `json:"attachmentIds,omitempty"`
}

type Run struct {
	StartedAt time.Time  `json:"startedAt"`
	EndedAt   *time.Time `json:"endedAt"`
	Identity
	ConversationID string `json:"conversationId"`
	Generation     string `json:"generation"`
	Phase          string `json:"phase"`
	CauseMessageID string `json:"causeMessageId,omitempty"`
	Reason         string `json:"reason,omitempty"`
}

type Request struct {
	Identity
	ConversationID string   `json:"conversationId"`
	Generation     string   `json:"generation"`
	RunID          string   `json:"runId"`
	Question       string   `json:"question"`
	Action         Action   `json:"action"`
	Choices        []Choice `json:"choices,omitempty"`
	Form           *Form    `json:"form,omitempty"`
	State          string   `json:"state"`
	ResponseMode   string   `json:"responseMode"`
	// Unanswerable says, in a sentence for a person, why an open request
	// cannot be answered from here now and where it can. Absent when it
	// can, and from a stream without forms.v1. ResponseMode is then
	// terminal, never live.
	Unanswerable string `json:"unanswerable,omitempty"`
	ExpiresAt    string `json:"expiresAt,omitempty"`
	CommandID    string `json:"commandId,omitempty"`
	// Outcome says how an answered request ended, only as far as the
	// agent's record or an acknowledgement says. Nil when nothing is known.
	Outcome *Outcome `json:"outcome,omitempty"`
}

// Outcome is what closed a request. Decision is allowed, denied or
// answered; ChoiceID is set only when the record or an acknowledgement
// names that very choice, never inferred from Decision or from what a
// client sent.
type Outcome struct {
	Decision string `json:"decision"`
	ChoiceID string `json:"choiceId,omitempty"`
}

type Change struct {
	Identity
	ConversationID string `json:"conversationId"`
	RunID          string `json:"runId"`
	Base           string `json:"base"`
	Head           string `json:"head"`
	Path           string `json:"path"`
	PatchRef       string `json:"patchRef"`
}

type Assignment struct {
	Identity
	ParentRunID         string `json:"parentRunId"`
	ChildConversationID string `json:"childConversationId"`
	Generation          string `json:"generation"`
	State               string `json:"state"`
	ChildRunID          string `json:"childRunId,omitempty"`
	ResultMessageID     string `json:"resultMessageId,omitempty"`
}

// A receipt uses the command ID. A human resolution is independent of native proof.
type Receipt struct {
	Identity
	State               string `json:"state"`
	Reason              string `json:"reason,omitempty"`
	CurrentRev          string `json:"currentRev,omitempty"`
	ConversationID      string `json:"conversationId,omitempty"`
	Generation          string `json:"generation,omitempty"`
	RunID               string `json:"runId,omitempty"`
	RequestID           string `json:"requestId,omitempty"`
	MessageID           string `json:"messageId,omitempty"`
	DraftID             string `json:"draftId,omitempty"`
	HoldReason          string `json:"holdReason,omitempty"`
	BlockingRequestID   string `json:"blockingRequestId,omitempty"`
	OriginalCommandID   string `json:"originalCommandId,omitempty"`
	Resolution          string `json:"resolution,omitempty"`
	ResolutionCommandID string `json:"resolutionCommandId,omitempty"`
	// SupersededBy, on a receipt refused with conversation_merged, names
	// the conversation to repeat the command in, as a new command.
	SupersededBy string `json:"supersededBy,omitempty"`
}

// Chunk belongs to one pinned patch or message body read.
type Chunk struct {
	Kind string `json:"kind"`
	Text string `json:"text"`
}
