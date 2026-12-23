package terminal

import (
	"strings"
	"unicode/utf8"
)

// cursorDialog (2026.11.05): a rule across the pane, "$  <command> in
// <folder>" and the question. The folder after the command shows that its
// end was drawn.
func cursorDialog(rows []string) (drawnCommand, string) {
	q := lastRow(rows, "Run this command?")
	if q < 2 {
		return drawnCommand{}, typedLayout
	}
	width := utf8.RuneCountInString(rows[q-2])
	if strings.Trim(rows[q-2], "─") != "" {
		return drawnCommand{}, typedLines
	}
	row, ok := strings.CutPrefix(rows[q-1], " $  ")
	at := strings.LastIndex(row, " in ")
	if !ok || at < 0 {
		return drawnCommand{}, typedLayout
	}
	if len(rows[q-1]) >= width {
		return drawnCommand{}, typedCut
	}
	return drawnCommand{row[:at], row[at+len(" in "):]}, ""
}
