package wire

import "unicode"

// Inspection is the target of a permission request, independent of its
// display title and the short Subject used to recognise the dialog.
// Text preserves spacing and line breaks. Show controls and invisible
// signs as visible escapes. A screen reading is always a preview.
// OmittedBytes counts bytes missing from the end after redaction.
type Inspection struct {
	Kind         string `json:"kind"`
	Text         string `json:"text"`
	Source       string `json:"source"`
	OmittedBytes int    `json:"omittedBytes,omitempty"`
	// OmittedUnknown says more is missing than was counted. OmittedBytes is
	// then at least 1, which an app that does not know this field reads as
	// cut, and is not a size to show.
	OmittedUnknown bool `json:"omittedUnknown,omitempty"`
	Redacted       bool `json:"redacted,omitempty"`
	Place
	// Elsewhere says the command runs in another folder than the session's,
	// or with variables of its own, or that neither is known.
	Elsewhere bool `json:"-"`
}

const MaxInspectionBytes = 16 << 10

const InspectionWarning = "Check the full request in the terminal"

// SourceDialog means the agent's dialog proves the command whole.
// SourceMissing is a tool request with only a title and no target.
const (
	SourceDialog  = "dialog"
	SourceMissing = "missing"
)

func (i Inspection) CompleteSource() bool {
	return i.Source == SourceHook || i.Source == SourceDialog
}

// SubjectKind reports whether kind is one this version knows how to show.
func SubjectKind(kind string) bool {
	return kind == SubjectCommand || kind == SubjectFile || kind == SubjectURL || kind == SubjectText
}

func InspectionSource(source string) bool {
	return source == SourceHook || source == SourceDialog || source == SourceScreen || source == SourceMissing
}

// HiddenInCommand includes joiners even inside emoji. No rendering
// convention can prove the underlying command contains them.
func HiddenInCommand(r rune) bool {
	return !unicode.IsPrint(r) || unicode.In(r, unicode.Other_Default_Ignorable_Code_Point, unicode.Variation_Selector)
}
