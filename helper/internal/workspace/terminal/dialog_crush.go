package terminal

import (
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

var crushField = regexp.MustCompile(`^ (Tool|Path|Desc) (.*)$`)

// crushDialog (0.100.0): a box over the chat with the tool, the folder and
// a description, then the command between blank rows, then the buttons.
func crushDialog(rows []string) (drawnCommand, string) {
	top, col := -1, -1
	for i, r := range rows {
		if at := strings.Index(r, "│  Permission Required "); at >= 0 {
			top, col = i, utf8.RuneCountInString(r[:at])
		}
	}
	if top < 0 {
		return drawnCommand{}, typedLayout
	}
	fields := map[string]string{}
	field, command := "", ""
	for _, r := range rows[top+1:] {
		cells := []rune(r)
		if len(cells) <= col || cells[col] != '│' {
			return drawnCommand{}, typedLayout
		}
		edge := slices.Index(cells[col+1:], '│')
		if edge < 0 {
			return drawnCommand{}, typedCut // the pane is narrower than the box
		}
		in := string(cells[col+1 : col+1+edge])
		text := strings.TrimSpace(in)
		m := crushField.FindStringSubmatch(in)
		switch {
		case strings.HasPrefix(text, "Allow ") && strings.HasSuffix(text, "Deny"):
			if command == "" || fields["Tool"] != "bash" {
				return drawnCommand{}, typedLayout
			}
			return drawnCommand{command, fields["Path"]}, ""
		case text == "":
			if field != "" {
				field = "-" // the fields end at the first blank row
			}
		case field == "-" && command != "":
			return drawnCommand{}, typedLines
		case field == "-":
			if !strings.HasPrefix(in, "   ") || !roomLeft(in) {
				return drawnCommand{}, typedCut
			}
			command = strings.TrimRight(in[3:], " ")
		case m != nil:
			field = m[1]
			fields[field] = strings.TrimSpace(m[2])
		case field != "":
			fields[field] += text
		}
	}
	return drawnCommand{}, typedLayout
}
