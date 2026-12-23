package terminal

import (
	"strings"
	"unicode/utf8"
)

// kimiDialog (2.5.3): between two rules, the question, the folder and
// "$ <command>", then the numbered choices.
func kimiDialog(rows []string) (drawnCommand, string) {
	q := -1
	for i, r := range rows {
		if strings.TrimSpace(r) == "▶ Run this command?" {
			q = i
		}
	}
	if q < 1 || q+3 >= len(rows) || strings.Trim(strings.TrimSpace(rows[q-1]), "─") != "" {
		return drawnCommand{}, typedLayout
	}
	folder, ok := strings.CutPrefix(strings.TrimSpace(rows[q+1]), "cwd: ")
	command, isCommand := strings.CutPrefix(strings.TrimSpace(rows[q+2]), "$ ")
	if !ok || !isCommand {
		return drawnCommand{}, typedLayout
	}
	if !strings.HasPrefix(strings.TrimPrefix(strings.TrimSpace(rows[q+3]), "▶ "), "1. ") {
		return drawnCommand{}, typedLines
	}
	if utf8.RuneCountInString(rows[q+2])+1 >= utf8.RuneCountInString(rows[q-1]) {
		return drawnCommand{}, typedCut
	}
	return drawnCommand{command, folder}, ""
}
