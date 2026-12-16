package approval

import (
	"context"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Free text is typed only where three things were recorded for the
// dialog: its field empty, the row and cursor that are its own, and how
// words look in it. Only Claude Code 2.1.347's question dialog has all
// three (detect/testdata/claude/ask): its free-text row, selected, draws
// the placeholder "Type something else" dim behind a reverse-video cursor
// while empty, and the words typed in plain text followed by the cursor.
// Its placeholder and the same words typed at the desk read alike without
// their styling, so the styled capture decides. A row the words would
// wrap was not recorded; such words are typed in the terminal.
//
// fieldRow is that row's one comparison: before the first character the
// row is exactly the placeholder, before Enter exactly the words, every
// space of them, on one row, and every other line as it was.

// claudePlaceholder is the empty free-text row of Claude Code 2.1.347.
const claudePlaceholder = "Type something else"

// styledTmux is a pane that can be read with its styling.
type styledTmux interface {
	CapturePaneStyled(ctx context.Context, target string) (string, error)
}

// fieldRow is the selected free-text row n of a capture: the text before
// its own words (the cursor mark and number), and its line.
type fieldRow struct {
	prefix string
	line   int
}

// findRow finds row n, selected, in plain capture screen.
func findRow(screen string, n int) (fieldRow, bool) {
	mark := "❯ " + strconv.Itoa(n) + ". "
	at, found := fieldRow{}, false
	for i, l := range strings.Split(screen, "\n") {
		if j := strings.Index(l, mark); j >= 0 && strings.TrimSpace(l[:j]) == "" {
			if found {
				return fieldRow{}, false
			}
			at, found = fieldRow{prefix: l[:j+len(mark)], line: i}, true
		}
	}
	return at, found
}

// rowHolds reports whether now is open with only row r changed, to
// exactly words on that one row: nothing wrapped under it, nothing else
// redrawn.
func rowHolds(open, now string, r fieldRow, words string) bool {
	a, b := strings.Split(strings.TrimRight(open, "\n"), "\n"), strings.Split(strings.TrimRight(now, "\n"), "\n")
	if len(a) != len(b) || r.line >= len(a) {
		return false
	}
	for i := range a {
		if i == r.line {
			if strings.TrimRight(b[i], " ") != r.prefix+words {
				return false
			}
			continue
		}
		if strings.TrimRight(a[i], " ") != strings.TrimRight(b[i], " ") {
			return false
		}
	}
	return true
}

// typeable reports whether words can be told on the row once typed: plain
// printable ASCII, no spaces at either end, and short enough not to wrap
// in a pane width wide.
func typeable(words, prefix string, width int) bool {
	if words == "" || strings.TrimSpace(words) != words {
		return false
	}
	for i := 0; i < len(words); i++ {
		if words[i] < 0x20 || words[i] > 0x7e {
			return false
		}
	}
	// The cursor takes a cell after the words, and the dialog leaves a
	// margin on the right.
	return utf8.RuneCountInString(prefix)+len(words)+4 <= width
}

// paneWidth is the width of the widest line of a capture: the dialog's
// rule spans the pane.
func paneWidth(screen string) int {
	w := 0
	for _, l := range strings.Split(screen, "\n") {
		w = max(w, utf8.RuneCountInString(l))
	}
	return w
}

var sgr = regexp.MustCompile("\x1b\\[([0-9;]*)m")

// styledRow returns the text of the styled line that reads prefix plus
// rest, and for each rune of rest whether it is reverse and dim.
func styledRow(styled, prefix string) (text string, reverse, dim []bool, ok bool) {
	for _, l := range strings.Split(styled, "\n") {
		var b strings.Builder
		var rev, dm []bool
		r, d := false, false
		for len(l) > 0 {
			if m := sgr.FindStringSubmatchIndex(l); m != nil && m[0] == 0 {
				for _, p := range strings.Split(l[m[2]:m[3]], ";") {
					switch p {
					case "", "0":
						r, d = false, false
					case "7":
						r = true
					case "27":
						r = false
					case "2":
						d = true
					case "22":
						d = false
					}
				}
				l = l[m[1]:]
				continue
			}
			c, size := utf8.DecodeRuneInString(l)
			b.WriteRune(c)
			rev, dm = append(rev, r), append(dm, d)
			l = l[size:]
		}
		line := b.String()
		if !strings.HasPrefix(line, prefix) {
			continue
		}
		skip := utf8.RuneCountInString(prefix)
		return strings.TrimPrefix(line, prefix), rev[skip:], dm[skip:], true
	}
	return "", nil, nil, false
}

// emptyRow reports whether the styled capture shows row r as the empty
// placeholder: its first letter under the cursor, the rest dim.
func emptyRow(styled string, r fieldRow) bool {
	text, rev, dim, ok := styledRow(styled, r.prefix)
	if !ok || strings.TrimRight(text, " ") != claudePlaceholder {
		return false
	}
	for i := range claudePlaceholder {
		if (i == 0) != rev[i] || (i > 0 && !dim[i]) {
			return false
		}
	}
	return true
}

// wordsRow reports whether the styled capture shows row r holding exactly
// words in plain text, the cursor right after them.
func wordsRow(styled string, r fieldRow, words string) bool {
	text, rev, dim, ok := styledRow(styled, r.prefix)
	if !ok || !strings.HasPrefix(text, words) || len(rev) <= len(words) || !rev[len(words)] ||
		strings.TrimSpace(text[len(words):]) != "" {
		return false
	}
	for i := range words {
		if rev[i] || dim[i] {
			return false
		}
	}
	return true
}
