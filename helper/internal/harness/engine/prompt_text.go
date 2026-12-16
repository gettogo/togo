package engine

import (
	"strings"
	"unicode"
)

// tmux pastes CR for each LF. All three editors read CR as a line break.
// Pi and Claude Code expand tabs before deciding whether to fold the paste.
func editorText(agent, text string) string {
	text = strings.ReplaceAll(text, "\r", "\n")
	if agent == "pi" || agent == "claude" {
		text = strings.ReplaceAll(text, "\t", "    ")
	}
	return text
}

// The editors use JavaScript trim and trimEnd.
func editorSpace(r rune) bool {
	return r == '\ufeff' || r != '\u0085' && unicode.IsSpace(r)
}

func claudeFolds(text string) bool {
	return strings.Count(text, "\n") >= 3 || pasteLength(text) > 800
}

func openCodeFold(text string) (string, bool) {
	trimmed := strings.TrimFunc(text, editorSpace)
	return trimmed, strings.Count(trimmed, "\n") >= 2 || pasteLength(trimmed) > 150
}

func piRecord(text string) string {
	return strings.TrimFunc(text, editorSpace)
}

func claudeRecord(text string) string {
	// The text inside a pasted_content block retains its last spaces.
	if claudeFolds(text) {
		return text
	}
	return strings.TrimRightFunc(text, editorSpace)
}

func openCodeRecord(text string) string {
	// Only the folded attachment is trimmed. A visible tab takes two
	// cells but stays a tab in the message.
	if trimmed, folded := openCodeFold(text); folded {
		return trimmed
	}
	return text
}

// RecordedText predicts exactly the bytes to compare with the user record.
// Use the same bytes for correlation, including after a restart. The message
// and the text pasted into the terminal keep the sender's own spelling.
func (t *PromptTarget) RecordedText(text string) string {
	agent := t.s.ad.Adapter.Adapter
	text = editorText(agent, text)
	switch agent {
	case "pi":
		return piRecord(text)
	case "claude":
		return claudeRecord(text)
	case "opencode2":
		return openCodeRecord(text)
	}
	return text
}
