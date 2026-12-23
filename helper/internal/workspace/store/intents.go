package store

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"

	"github.com/gettogo/togo/helper/internal/wire/workspace"
)

// Effect kinds: what the dispatcher types or calls.
const (
	kindPrompt = "prompt"
	kindAnswer = "answer"
	kindStop   = "stop"
	kindStart  = "start"
)

// Intent is one workspace command after the caller has authenticated it and
// checked its scope. Each operation has its own type.
type Intent interface {
	op() string
	check() error
}

// Start opens a new conversation for an agent in a project.
type Start struct {
	ProjectID, Agent, Route string
}

// DraftPut replaces a conversation's shared draft at a known revision.
// Empty text clears it.
type DraftPut struct {
	ConversationID, Generation, DraftRev string
	Text, ReplyTo                        string
	AttachmentIDs                        []string
}

// Send sends a prompt, either the draft at DraftRev or inline Content.
// Mode "now" goes only if it can go at once; "queue" waits its turn.
type Send struct {
	ConversationID, Generation, Mode string
	DraftRev                         string
	Content                          *Content
	// QueueOwner is a local binding stamp, never part of client input or command identity.
	QueueOwner string `json:"-"`
}

// Content is the inline text of a send.
type Content struct {
	Text, ReplyTo string
	AttachmentIDs []string
}

// Answer binds one choice or the complete form to the displayed revision.
type Answer struct {
	ConversationID, Generation, RunID, RequestID, RequestRev, ChoiceID string
	Text                                                               string
	// Legacy selects the first-question projection. It is not part of the intent.
	Legacy bool `json:"-"`
	// PlaceUnseen says the client does not show where a command runs. It
	// is not part of the intent either.
	PlaceUnseen bool                     `json:"-"`
	Answers     *[]workspace.FieldAnswer `json:"answers,omitempty"`
}

// Resolve records the person's word on an uncertain delivery: "arrived",
// or "send_again" as a new attempt linked to the original.
type Resolve struct {
	ConversationID, Generation, OriginalCommandID, ReceiptRev, Decision string
	RunID, RequestID, RequestRev, ChoiceID                              string
	Form                                                                bool `json:"form,omitempty"`
}

// Stop interrupts a run at the revision the person saw.
type Stop struct {
	ConversationID, Generation, RunID, RunRev string
}

// Advance moves the read marker of a conversation forward to a message.
type Advance struct {
	ConversationID, Generation, MessageID string
}

// SetMark gives a project the mark and colour a person chose. Both are
// names from markNames.
type SetMark struct {
	ProjectID, Mark, Tint string
}

func (Start) op() string    { return "start" }
func (DraftPut) op() string { return "draft.put" }
func (Send) op() string     { return "send" }
func (Answer) op() string   { return "answer" }
func (Resolve) op() string  { return "delivery.resolve" }
func (Stop) op() string     { return "stop" }
func (Advance) op() string  { return "read.advance" }
func (SetMark) op() string  { return "project.mark" }

func (i Start) check() error {
	if i.ProjectID == "" || i.Agent == "" || (i.Route != "terminal" && i.Route != "direct") {
		return invalid("start needs a project, an agent and a terminal or direct route")
	}
	return nil
}

func (i DraftPut) check() error {
	if i.ConversationID == "" || i.Generation == "" || i.DraftRev == "" {
		return invalid("draft.put needs a conversation, generation and draft revision")
	}
	return nil
}

func (i Send) check() error {
	if i.ConversationID == "" || i.Generation == "" || (i.Mode != "now" && i.Mode != "queue") {
		return invalid("send needs a conversation, generation and mode")
	}
	if (i.DraftRev == "") == (i.Content == nil) {
		return invalid("send needs exactly one of a draft revision or content")
	}
	return nil
}

func (i Answer) check() error {
	if i.ConversationID == "" || i.Generation == "" || i.RunID == "" || i.RequestID == "" || i.RequestRev == "" {
		return invalid("answer needs conversation, generation, run, request and request revision")
	}
	if (i.Answers == nil) == (i.ChoiceID == "") || i.Answers != nil && (i.Text != "" || *i.Answers == nil || !workspace.ValidAnswers(*i.Answers)) {
		return invalid("answer needs one choice or a whole form")
	}
	return nil
}

func (i Resolve) check() error {
	if i.ConversationID == "" || i.Generation == "" || i.OriginalCommandID == "" || i.ReceiptRev == "" {
		return invalid("delivery.resolve needs conversation, generation, original command and receipt revision")
	}
	if i.Decision != "arrived" && i.Decision != "send_again" {
		return invalid("delivery.resolve decision")
	}
	named := 0
	for _, v := range []string{i.RunID, i.RequestID, i.RequestRev, i.ChoiceID} {
		if v != "" {
			named++
		}
	}
	if i.Form {
		if named != 3 || i.ChoiceID != "" {
			return invalid("form resolution needs run, request and request revision")
		}
		return nil
	}
	if named != 0 && named != 4 {
		return invalid("delivery.resolve names all of run, request, request revision and choice, or none")
	}
	return nil
}

func (i Stop) check() error {
	if i.ConversationID == "" || i.Generation == "" || i.RunID == "" || i.RunRev == "" {
		return invalid("stop needs conversation, generation, run and run revision")
	}
	return nil
}

func (i Advance) check() error {
	if i.ConversationID == "" || i.Generation == "" || i.MessageID == "" {
		return invalid("read.advance needs conversation, generation and message")
	}
	return nil
}

func (i SetMark) check() error {
	if i.ProjectID == "" || !knownMark(i.Mark) || !knownMark(i.Tint) {
		return invalid("project.mark needs a project and a known mark and tint")
	}
	return nil
}

// intentHash identifies what a command asked for. The principal is part of
// it, so one device cannot pick up another's receipt by guessing its ID.
// Only the hash is stored; the text it covers stays in the draft or message.
func intentHash(principal string, in Intent) (string, error) {
	b, err := json.Marshal(struct {
		Principal, Op string
		Intent        Intent
	}{principal, in.op(), in})
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:]), nil
}

// payload is the frozen input of an effect. A second attempt reuses it as is.
type payload struct {
	HookProofOnly bool     `json:"hookProofOnly,omitempty"`
	FormDigest    string   `json:"formDigest,omitempty"`
	Typed         bool     `json:"typed,omitempty"`
	QueueOwner    string   `json:"queueOwner,omitempty"`
	Released      bool     `json:"released,omitempty"`
	Proof         string   `json:"proof,omitempty"`
	Text          string   `json:"text,omitempty"`
	ReplyTo       string   `json:"replyTo,omitempty"`
	AttachmentIDs []string `json:"attachmentIds,omitempty"`
	RequestNative string   `json:"requestNative,omitempty"`
	ChoiceID      string   `json:"choiceId,omitempty"`
}
