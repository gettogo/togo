// Package workspace defines the opt-in stream shared by workspace producers and readers.
package workspace

import "time"

// PartialEvery follows the harness engine's minimum gap per streaming item.
const PartialEvery = 250 * time.Millisecond

type Open struct {
	Features []string `json:"features"`
	MaxFrame int      `json:"maxFrame"`
}

type Route struct {
	Agent string `json:"agent"`
	Route string `json:"route"`
}

type Opened struct {
	HostID   string   `json:"hostId"`
	Epoch    string   `json:"epoch"`
	Features []string `json:"features"`
	MaxFrame int      `json:"maxFrame"`
	Routes   []Route  `json:"routes"`
}

type Read struct {
	View           string `json:"view"`
	ConversationID string `json:"conversationId,omitempty"`
	MessageID      string `json:"messageId,omitempty"`
	MessageRev     string `json:"messageRev,omitempty"`
	Direction      string `json:"direction,omitempty"`
	ChangeID       string `json:"changeId,omitempty"`
	ChangeRev      string `json:"changeRev,omitempty"`
	CommandID      string `json:"commandId,omitempty"`
	Page           string `json:"page,omitempty"`
}

type Page struct {
	Items  Items  `json:"items"`
	Cursor string `json:"cursor"`
	Next   string `json:"next,omitempty"`
}

type Follow struct {
	After string `json:"after"`
}

type Append struct {
	ID          string `json:"id"`
	PreviousRev string `json:"previousRev"`
	Rev         string `json:"rev"`
	Offset      int    `json:"offset"`
	Text        string `json:"text"`
}

type Event struct {
	Append   []Append   `json:"append,omitempty"`
	Previous string     `json:"previous"`
	Cursor   string     `json:"cursor"`
	Put      Items      `json:"put"`
	Remove   []Identity `json:"remove"`
}

// An unpageable event requires a new snapshot. Never advance the old cursor.
type Reset struct {
	Reset string `json:"reset"`
}

type Content struct {
	Text          string    `json:"text"`
	ReplyTo       string    `json:"replyTo,omitempty"`
	AttachmentIDs *[]string `json:"attachmentIds,omitempty"`
}

// Command is a wire shape. Validate the operation-specific fields before use.
// A non-nil pointer to empty text clears a draft. A send consumes a revision or inline content.
type Command struct {
	CommandID      string    `json:"commandId"`
	Op             string    `json:"op"`
	ConversationID string    `json:"conversationId,omitempty"`
	Generation     string    `json:"generation,omitempty"`
	ProjectID      string    `json:"projectId,omitempty"`
	Agent          string    `json:"agent,omitempty"`
	Route          string    `json:"route,omitempty"`
	DraftRev       string    `json:"draftRev,omitempty"`
	Text           *string   `json:"text,omitempty"`
	ReplyTo        string    `json:"replyTo,omitempty"`
	AttachmentIDs  *[]string `json:"attachmentIds,omitempty"`
	Mode           string    `json:"mode,omitempty"`
	Content        *Content  `json:"content,omitempty"`
	RunID          string    `json:"runId,omitempty"`
	RunRev         string    `json:"runRev,omitempty"`
	RequestID      string    `json:"requestId,omitempty"`
	RequestRev     string    `json:"requestRev,omitempty"`
	ChoiceID       string    `json:"choiceId,omitempty"`
	// An empty array submits a form whose active fields are all optional.
	Answers *[]FieldAnswer `json:"answers,omitempty"`
	// A resolution refers to the frozen form answer without resubmitting it.
	Form              bool   `json:"form,omitempty"`
	OriginalCommandID string `json:"originalCommandId,omitempty"`
	ReceiptRev        string `json:"receiptRev,omitempty"`
	Decision          string `json:"decision,omitempty"`
	MessageID         string `json:"messageId,omitempty"`
	Mark              string `json:"mark,omitempty"`
	Tint              string `json:"tint,omitempty"`
}
