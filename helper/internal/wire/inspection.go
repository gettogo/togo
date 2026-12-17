package wire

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
	Redacted     bool   `json:"redacted,omitempty"`
}

const MaxInspectionBytes = 16 << 10

const InspectionWarning = "Check the full request in the terminal"
