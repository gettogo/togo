package wire

import (
	"encoding/json"
	"time"
)

// Approval is a pending question for the user. State is always "pending"
// on the wire: answered approvals are announced by approval.closed and
// never listed. Detail is a bounded preview for older apps. Inspection
// carries the target before any title or subject formatting.
type Approval struct {
	// OfferID links a question to its own in-process ask, even while opening.
	OfferID   string   `json:"-"`
	RequestID string   `json:"requestId"`
	SessionID *string  `json:"sessionId"`
	Bib       *string  `json:"bib"`
	Agent     string   `json:"agent"`
	Source    string   `json:"source"`
	Title     string   `json:"title"`
	Detail    *string  `json:"detail"`
	Subject   *Subject `json:"subject"`
	Snippet   string   `json:"snippet"`
	Options   []Option `json:"options"`
	AllowText bool     `json:"allowText"`
	// Inspection describes the target independently of Subject.
	Inspection *Inspection `json:"inspection,omitempty"`
	// SignIn is set when the prompt is a sign-in step (signin.v1).
	SignIn *SignIn `json:"signIn,omitempty"`
	// Answerable is false while no answer from the phone can be delivered
	// (no options and no fingerprint yet). Nil means true.
	Answerable *bool      `json:"answerable,omitempty"`
	CreatedAt  time.Time  `json:"createdAt"`
	ExpiresAt  *time.Time `json:"expiresAt"`
	State      string     `json:"state"`
	// Command is the exact command a permission dialog asks about, when
	// the agent's hook named it and the dialog on screen shows it whole.
	// Path and Change are the file and the change, as drawn, of a file
	// dialog the agent's hook named the same way. These fields are
	// internal evidence for typed answers, independent of the public preview.
	Command string `json:"-"`
	Path    string `json:"-"`
	Change  string `json:"-"`
}

// MarshalJSON writes nil Options as [], which the schema requires.
func (a Approval) MarshalJSON() ([]byte, error) {
	type plain Approval
	if a.Options == nil {
		a.Options = []Option{}
	}
	return json.Marshal(plain(a))
}

// StatePending is the only Approval.State on the wire.
const StatePending = "pending"

type ApprovalOpenEvent struct {
	Approval Approval `json:"approval"`
	// Restored marks a request the helper opened again after a
	// restart, already announced before it: the push sender does not
	// ring for it again. In-process only, never sent.
	Restored bool `json:"-"`
	// Replaces names the retired offer of this same prompt, for push only.
	Replaces string `json:"-"`
}

type ApprovalClosedEvent struct {
	// A replacement retires the answer, not the phone's notification.
	// The real close clears any older notification of this prompt too.
	Replaced   bool     `json:"-"`
	Retired    []string `json:"-"`
	RequestID  string   `json:"requestId"`
	Resolution string   `json:"resolution"`
	// ReplacedBy names the next request for the same prompt on a gone close.
	// It never transfers an answer or changes which notification to clear.
	ReplacedBy string `json:"replacedBy,omitempty"`
}

// A desk answer, phone answer or expiry always stands on its own.
func (e ApprovalClosedEvent) MarshalJSON() ([]byte, error) {
	type plain ApprovalClosedEvent
	if e.Resolution != ResolutionGone || e.ReplacedBy == e.RequestID {
		e.ReplacedBy = ""
	}
	return json.Marshal(plain(e))
}
