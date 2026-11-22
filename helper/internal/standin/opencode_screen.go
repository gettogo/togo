package standin

import "strings"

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
