package terminal

import (
	"strings"
)

// copilotDialog (1.0.107): a box whose heading and rule stand over a box
// of its own around the command, then the question.
func copilotDialog(rows []string) (drawnCommand, string) {
	end := -1
	var in []string
	for i := len(rows) - 1; i >= 0 && end < 0; i-- {
		if s, ok := insideOf(rows[i], "│"); ok && strings.TrimSpace(s) == "Do you want to run this command?" {
			end = i
		}
	}
	for i := end - 1; i >= 0; i-- {
		s, ok := insideOf(rows[i], "│")
		if !ok {
			if !borderRow(rows[i], "╭", "╮") {
				return drawnCommand{}, typedLayout
			}
			break
		}
		if strings.TrimSpace(s) != "" {
			in = append([]string{s}, in...)
		}
	}
	bottom := len(in) - 1
	if bottom < 4 || !borderRow(in[bottom], "╰", "╯") {
		return drawnCommand{}, typedLayout
	}
	if !borderRow(in[bottom-2], "╭", "╮") {
		return drawnCommand{}, typedLines
	}
	if strings.Trim(strings.TrimSpace(in[bottom-3]), "─") != "" {
		return drawnCommand{}, typedLayout
	}
	s, ok := insideOf(in[bottom-1], "│")
	if !ok || !strings.HasPrefix(s, " ") {
		return drawnCommand{}, typedLayout
	}
	if !roomLeft(s) {
		return drawnCommand{}, typedCut
	}
	return drawnCommand{command: strings.TrimRight(s[1:], " ")}, ""
}
