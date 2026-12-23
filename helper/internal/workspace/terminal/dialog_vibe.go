package terminal

import (
	"regexp"
	"strings"
)

var vibeTitle = regexp.MustCompile(`^Permission for the file_system\.bash tool( \([^()]*\))?$`)

// vibeDialog (3.1.0): a box with the title, which wraps, the command, a
// blank row and the numbered choices.
func vibeDialog(rows []string) (drawnCommand, string) {
	top := -1
	for i, r := range rows {
		if s, ok := insideOf(r, "│"); ok && strings.HasPrefix(s, " Permission for the ") && i > 0 && borderRow(rows[i-1], "┌", "┐") {
			top = i
		}
	}
	if top < 0 {
		return drawnCommand{}, typedLayout
	}
	var title []string
	for _, r := range rows[top:] {
		s, ok := insideOf(r, "│")
		if !ok {
			return drawnCommand{}, typedLayout
		}
		if strings.TrimSpace(s) != "" {
			title = append(title, s)
			continue
		}
		last := len(title) - 1
		if last < 1 || !strings.HasPrefix(title[last], " ") {
			return drawnCommand{}, typedLayout
		}
		if !vibeTitle.MatchString(strings.Join(strings.Fields(strings.Join(title[:last], " ")), " ")) {
			return drawnCommand{}, typedLines
		}
		if !roomLeft(title[last]) {
			return drawnCommand{}, typedCut
		}
		return drawnCommand{command: strings.TrimRight(title[last][1:], " ")}, ""
	}
	return drawnCommand{}, typedLayout
}
