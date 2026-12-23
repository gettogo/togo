package workspace

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/inspection"
	"github.com/gettogo/togo/helper/internal/wire"
)

type Item interface{ workspaceItem() }

func (Identity) workspaceItem() {}
func (Chunk) workspaceItem()    {}

type Items []Item

// Unreadable replaces the previous cached record, including any enabled
// answer. It is local to the reader and never asserts a terminal state.
type Unreadable struct {
	Identity
	Unreadable bool `json:"unreadable"`
}

// Decode each item independently so a future kind or broken entry cannot
// strand the subscriber at the same cursor. Never log the input or payload.
func (items *Items) UnmarshalJSON(data []byte) error {
	var raw []json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	if raw == nil {
		return errors.New("expected workspace items array")
	}
	decoded := make(Items, 0, len(raw))
	for index, b := range raw {
		var h Identity
		// The decoder may recover two identity fields when the third is bad.
		err := json.Unmarshal(b, &h)
		var item Item
		if err == nil {
			item = decodeItem(h, b)
		}
		if item == nil {
			slog.Warn("unreadable workspace item", "index", index)
			item = &Unreadable{h, true}
		}
		decoded = append(decoded, item)
	}
	*items = decoded
	return nil
}

func decodeItem(h Identity, b []byte) Item {
	if h.Kind == "body" || h.Kind == "patch" {
		var chunk Chunk
		if json.Unmarshal(b, &chunk) == nil && hasFields(b, "text") {
			return &chunk
		}
		return nil
	}
	if h.ID == "" || h.Rev == "" {
		return nil
	}
	var item Item
	switch h.Kind {
	case "conversation":
		item = &Conversation{}
	case "draft":
		item = &Draft{}
	case "message":
		item = &Message{}
	case "run":
		item = &Run{}
	case "request":
		item = &Request{}
	case "change":
		item = &Change{}
	case "assignment":
		item = &Assignment{}
	case "receipt":
		item = &Receipt{}
	default:
		return nil
	}
	if json.Unmarshal(b, item) != nil {
		return nil
	}
	if !readable(item, b) {
		return nil
	}
	return item
}

func hasFields(data []byte, keys ...string) bool {
	var fields map[string]json.RawMessage
	if json.Unmarshal(data, &fields) != nil {
		return false
	}
	for _, k := range keys {
		if fields[k] == nil || string(fields[k]) == "null" {
			return false
		}
	}
	return true
}

func readable(item Item, data []byte) bool {
	switch v := item.(type) {
	case *Conversation:
		return !v.UpdatedAt.IsZero() && v.ProjectID != "" && v.Agent != "" && v.Generation != "" && v.Actions != nil &&
			(v.Route == "terminal" || v.Route == "direct") && v.Availability != "" && hasFields(data, "title")
	case *Draft:
		return v.ConversationID != "" && hasFields(data, "text")
	case *Message:
		if _, err := v.Position.Number(); err != nil || v.At.IsZero() || v.ConversationID == "" || v.Author == "" || v.State == "" {
			return false
		}
		if v.Reason != "" && (v.Author != "user" || v.State != "withdrawn" || v.CommandID == "") {
			return false
		}
		if v.Item != nil {
			return v.Body == nil && v.BodyRef == "" && readableHarness(v)
		}
		return (v.Body != nil) != (v.BodyRef != "")
	case *Run:
		return !v.StartedAt.IsZero() && v.ConversationID != "" && v.Generation != "" && v.Phase != ""
	case *Request:
		return v.readable(data)
	case *Change:
		return v.ConversationID != "" && v.RunID != "" && v.Base != "" && v.Head != "" && v.Path != "" && v.PatchRef != ""
	case *Assignment:
		return v.ParentRunID != "" && v.ChildConversationID != "" && v.Generation != "" && v.State != ""
	case *Receipt:
		switch v.State {
		case "uncertain", "refused":
			return v.Reason != "" && (v.Reason != "conversation_merged" || v.SupersededBy != "")
		case "accepted":
			return (v.HoldReason == "request_pending") == (v.BlockingRequestID != "")
		case "withdrawn", "applied":
			return v.HoldReason == "" && v.BlockingRequestID == ""
		case "settled":
			// An answer whose request closed with nothing tying it to this
			// answer: the reason says how the record closed it.
			switch v.Reason {
			case "closed_as_sent", "closed_otherwise", "closed_unknown":
				return v.HoldReason == "" && v.BlockingRequestID == ""
			}
		}
	}
	return false
}

func (r Request) readable(data []byte) bool {
	if r.ConversationID == "" || r.Generation == "" || r.RunID == "" || strings.TrimSpace(r.Question) == "" ||
		!r.answerShape(data) {
		return false
	}
	switch r.State {
	case "open", "claimed", "answered", "expired", "cancelled", "uncertain":
	default:
		return false
	}
	if r.ResponseMode != "live" && r.ResponseMode != "message" && r.ResponseMode != "terminal" {
		return false
	}
	if r.ExpiresAt != "" {
		if _, err := time.Parse(time.RFC3339Nano, r.ExpiresAt); err != nil {
			return false
		}
	}
	seen := make(map[string]bool, len(r.Choices))
	for _, choice := range r.Choices {
		if choice.ID == "" || strings.TrimSpace(choice.Label) == "" || seen[choice.ID] {
			return false
		}
		seen[choice.ID] = true
	}
	if o := r.Outcome; o != nil {
		// Only an answered request says how it ended, and only with a
		// choice it offered.
		switch o.Decision {
		case "allowed", "denied", "answered":
		default:
			return false
		}
		if r.State != "answered" || o.ChoiceID != "" && !seen[o.ChoiceID] {
			return false
		}
	}
	return true
}

type actionFields struct {
	SubjectKind, Command, Source, OmittedBytes, Redacted, OmittedUnknown, Cwd, Env, PlaceCut, PlaceRedacted json.RawMessage
}

// An inspection names exactly one piece of text. A missing source is a
// legacy summary, never evidence that a command is shown whole.
func (a Action) readable(raw actionFields) bool {
	if a.Kind == "" || a.Target == "" || a.OmittedBytes < 0 {
		return false
	}
	for _, f := range []json.RawMessage{raw.Cwd, raw.Env, raw.PlaceCut, raw.PlaceRedacted} {
		// Where a command runs says nothing of anything else.
		if f != nil && (string(f) == "null" || a.Command == "" || raw.Source == nil) {
			return false
		}
	}
	if raw.OmittedUnknown != nil && (string(raw.OmittedUnknown) == "null" || raw.Source == nil || a.OmittedUnknown && a.OmittedBytes == 0) {
		return false
	}
	if !inspection.PlaceFits(a.Place) {
		return false
	}
	if raw.SubjectKind != nil {
		if a.Kind != "question" || a.SubjectKind == "" || raw.Source == nil {
			return false
		}
		a.Kind = a.SubjectKind
		if !wire.SubjectKind(a.Kind) {
			// A newer helper's subject. Keep the question answerable and
			// its text bounded, but never read the text as proven whole.
			return wire.InspectionSource(a.Source) && string(raw.OmittedBytes) != "null" && string(raw.Redacted) != "null" &&
				len(a.Command) <= wire.MaxInspectionBytes && len(a.Target) <= wire.MaxInspectionBytes
		}
	}
	if a.Kind == wire.SubjectCommand && a.Command == "" {
		return false
	}
	if raw.Source == nil {
		return a.Source == "" && raw.OmittedBytes == nil && raw.Redacted == nil &&
			(a.Kind != wire.SubjectCommand || strings.TrimSpace(a.Command) != "")
	}
	if !wire.InspectionSource(a.Source) ||
		string(raw.OmittedBytes) == "null" || string(raw.Redacted) == "null" {
		return false
	}
	switch a.Kind {
	case wire.SubjectCommand:
		return len(a.Command) <= wire.MaxInspectionBytes
	case wire.SubjectFile, wire.SubjectURL, wire.SubjectText:
		return raw.Command == nil && len(a.Target) <= wire.MaxInspectionBytes
	}
	return false
}

func readableHarness(m *Message) bool {
	i := m.Item
	if i.ID == "" || i.Seq <= 0 || i.At.IsZero() {
		return false
	}
	switch i.Kind {
	case harness.KindUser:
		return i.User != nil && len(i.User.Text) <= harness.MaxItemText && validImages(i.User.Images)
	case harness.KindThinking, harness.KindAssistant:
		b := streamBody(i)
		return b != nil && b.AppendFrom == nil && len(b.Text) <= harness.MaxItemText
	case harness.KindTool:
		return i.Tool != nil && i.Tool.CallID != "" && i.Tool.State != "" && i.Tool.Category != "" && len(i.Tool.Output) <= harness.MaxToolOutput && validImages(i.Tool.Images) && utf8.RuneCountInString(i.Tool.Title) <= harness.MaxTitle
	case harness.KindTurn:
		return i.Turn != nil && i.Turn.State != ""
	case harness.KindApproval:
		return i.Approval != nil && i.Approval.RequestID != "" && m.RequestID != ""
	case harness.KindQuestion:
		if i.Question == nil || len(i.Question.Questions) == 0 || m.RequestID == "" {
			return false
		}
		f := Form{Questions: i.Question.Questions}
		if f.Secret() {
			if i.Question.Answerable == nil || *i.Question.Answerable || !f.Valid() {
				return false
			}
			// An empty list can mark closure, but carries no submitted values.
			for _, values := range i.Question.Answered {
				if len(values) > 0 {
					return false
				}
			}
		}
		return true
	case harness.KindPlan:
		return i.Plan != nil
	case harness.KindAgent:
		return i.Agent != nil && i.Agent.State != ""
	case harness.KindBackground:
		return i.Background != nil && i.Background.State != ""
	case harness.KindNotice:
		return i.Notice != nil && i.Notice.Code != ""
	case harness.KindShell:
		return i.Shell != nil && i.Shell.State != ""
	}
	return false
}

func streamBody(i *harness.Item) *harness.TextBody {
	switch i.Kind {
	case harness.KindAssistant:
		return i.Assistant
	case harness.KindThinking:
		return i.Thinking
	}
	return nil
}

// Apply extends a partial message only on an exact byte boundary. On false,
// ignore a replay of the same rev, otherwise fetch the full message by ID.
func (a Append) Apply(m *Message) bool {
	if m == nil || m.State != "streaming" || a.ID == "" || a.ID != m.ID || a.PreviousRev == "" || a.PreviousRev != m.Rev ||
		a.Rev == "" || a.Rev == m.Rev || a.Text == "" || !utf8.ValidString(a.Text) {
		return false
	}
	dst := m.Body
	if m.Item != nil {
		b := streamBody(m.Item)
		if b == nil || !b.Partial || b.AppendFrom != nil {
			return false
		}
		dst = &b.Text
	}
	if dst == nil || len(*dst) != a.Offset || len(a.Text) > harness.MaxItemText-a.Offset {
		return false
	}
	*dst += a.Text
	m.Rev = a.Rev
	return true
}

func validImages(images []harness.ImageRef) bool {
	for _, image := range images {
		if len(image.Data) > base64.RawURLEncoding.EncodedLen(harness.MaxInlineImage) {
			return false
		}
		if _, err := base64.RawURLEncoding.DecodeString(image.Data); err != nil {
			return false
		}
	}
	return true
}
