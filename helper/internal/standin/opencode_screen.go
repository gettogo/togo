package standin

import (
	"fmt"
	"strings"
	"unicode/utf16"
)

// OpenCodeFooter is the two rows at the bottom of OpenCode 2.x's screen: the
// input line and, under it, the composer's footer "┃  Build · <model>
// <provider>", which the adapter waits for before it types a prompt
// (opencode2.yaml ready) and reads the mode from (modes.screen). Every row
// fits cols.
func OpenCodeFooter(cols int, model, cwd, typed string, busy bool) []string {
	input := "┃"
	if typed != "" {
		input = "┃  " + clipTail(strings.NewReplacer("\n", " ", "\r", " ").Replace(typed), cols-3)
	}
	status := "┃  Build · " + model
	if busy {
		status += "  ⠋ Working…"
	}
	return []string{clipHead(input, cols), clipHead(status, cols)}
}

// As on the 2.x terminal, the input has a blank row above and below
// and a rule under the model. Only the home screen shows a placeholder.
func openCodeComposer(home bool) func(int, string, string, string, bool) []string {
	return func(cols int, model, cwd, typed string, busy bool) []string {
		if busy {
			home = false
		}
		if home && typed == "" {
			typed = "Ask anything… \"What is this project?\""
		}
		rows := OpenCodeFooter(cols, model, cwd, typed, busy)
		return []string{"┃", rows[0], "┃", rows[1], "╹" + strings.Repeat("▀", cols-2)}
	}
}

// OpenCode 2.2.5 draws a large paste as a badge and inserts a
// separator after it. The editor retains the full text for submission.
func openCodeBadge(text string) string {
	text = strings.TrimSpace(text)
	lines := 1 + strings.Count(text, "\n")
	if lines <= 2 && len(utf16.Encode([]rune(text))) <= 150 {
		return ""
	}
	return fmt.Sprintf("[Pasted ~%d lines]", lines)
}
