package detect

import (
	"strings"
	"unicode/utf8"
)

// Shows reports whether c's rows are text and nothing else, letter for
// letter. Only the breaks the terminal made are undone: a row ends where
// the next word did not fit, which takes the one space before it, or in
// the middle of a word wider than the box, which starts on a row of its
// own. What the screen cannot tell is not shown: spaces at the end of a
// line, more than one at a break, or one after a word as wide as the box,
// which draws as that word going on.
func (c Choice) Shows(text string) bool {
	rows := trimEnd(c.Drawn)
	for _, line := range trimEnd(strings.Split(text, "\n")) {
		for {
			if len(rows) == 0 {
				return false
			}
			row := rows[0]
			rest, ok := strings.CutPrefix(line, row)
			if !ok {
				return false
			}
			rows = rows[1:]
			if rest == "" {
				break
			}
			if row == "" {
				return false
			}
			if next, spaced := strings.CutPrefix(rest, " "); spaced {
				word, _, _ := strings.Cut(next, " ")
				if word == "" || cells(row)+1+cells(word) <= c.Width || full(row, c.Width) {
					return false
				}
				line = next
				continue
			}
			first, _ := utf8.DecodeRuneInString(rest)
			if strings.Contains(row, " ") || cells(row)+runeCells(first) <= c.Width {
				return false
			}
			line = rest
		}
	}
	return len(rows) == 0
}

// full reports a row that is one word as wide as the box.
func full(row string, width int) bool { return !strings.Contains(row, " ") && cells(row) >= width }

// trimEnd drops the empty rows at the end.
func trimEnd(rows []string) []string {
	for len(rows) > 0 && rows[len(rows)-1] == "" {
		rows = rows[:len(rows)-1]
	}
	return rows
}
