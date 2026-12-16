package wire

import (
	"crypto/sha256"
	"encoding/hex"
)

// FileEdit is a change an agent's file tool is about to make: the text
// with OldSum replaced by the text with NewSum in the file at Path, or,
// for Write, the file written with the text ContentSum. Only sums and
// lengths of the text leave the hook, never the text: a dialog is tied to
// the change by drawing text whose sums agree.
type FileEdit struct {
	Path       string `json:"path"`
	OldSum     string `json:"oldSum,omitempty"`
	OldLen     int    `json:"oldLen,omitempty"`
	NewSum     string `json:"newSum,omitempty"`
	NewLen     int    `json:"newLen,omitempty"`
	All        bool   `json:"all,omitempty"`
	Write      bool   `json:"write,omitempty"`
	ContentSum string `json:"contentSum,omitempty"`
}

// EditOf is the FileEdit of replacing old by new in the file at path.
func EditOf(path, old, new string, all bool) FileEdit {
	return FileEdit{Path: path, OldSum: TextSum(old), OldLen: len(old), NewSum: TextSum(new), NewLen: len(new), All: all}
}

// WriteOf is the FileEdit of writing content to the file at path.
func WriteOf(path, content string) FileEdit {
	return FileEdit{Path: path, Write: true, ContentSum: TextSum(content)}
}

// TextSum is the sum FileEdit keeps of a text.
func TextSum(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}
