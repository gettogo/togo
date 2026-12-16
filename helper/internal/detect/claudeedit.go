package detect

import (
	"regexp"
	"strconv"
	"strings"

	"github.com/gettogo/togo/helper/internal/wire"
)

// Claude Code 2.1.347 draws a file edit between the same two rules as a
// command (testdata/claude/edits): "Edit file" and the path above them,
// and between them each line of the change and a few around it, numbered,
// with a mark: "-" removed, "+" added, " " unchanged. "Create file" draws
// the whole new file numbered, without marks. A line too long for the
// pane is cut where the pane ends and goes on in the next row, under the
// mark. A change too long for the screen scrolls away above.
//
// The prompt's fingerprint covers only the question and its choices
// there, the same for every edit of a file. An answer is typed only when
// the drawn change is the one the agent's hook named: removed and added
// lines whole, explained by its old and new text replacing each other
// once, or, for a new file, every line of its content. The hook passes
// on only sums of that text, so the drawn text is checked against them.
// A capture drops spaces at the end of a line; a change with such spaces
// does not agree and is not tied. Replacing every occurrence, and
// overwriting a file, are not tied either: their dialogs were not
// recorded drawing all of the change.

var (
	// A numbered row; a blank line loses its mark and text to the capture.
	editRow    = regexp.MustCompile(`^( +\d+)(?: ([ +-])(.*))?$`)
	createRow  = regexp.MustCompile(`^( +\d+)(?: (.*))?$`)
	editMore   = regexp.MustCompile(`^( +)([+-])(.*)$`)
	createMore = regexp.MustCompile(`^( +)(\S.*)$`)
)

// ClaudeEdit says how far screen shows Claude Code's dialog for edit e,
// and the change as drawn, which is what a person is shown.
func ClaudeEdit(screen string, e wire.FileEdit) (Shown, string) {
	width, above, body, ok := claudeFenced(screen)
	if !ok || len(above) < 2 {
		return ShownUnread, ""
	}
	heading, path := CleanLine(above[len(above)-2]), CleanLine(above[len(above)-1])
	switch {
	case e.Write && heading != "Create file", !e.Write && heading != "Edit file":
		return ShownNot, ""
	case path == "" || (e.Path != path && !strings.HasSuffix(e.Path, "/"+path)):
		return ShownNot, ""
	case e.All || (e.Write && e.ContentSum == "") || (!e.Write && (e.OldSum == "" || e.OldLen == 0)):
		return ShownNot, ""
	}
	lines, marks, ok := claudeEditLines(body, width, e.Write)
	if !ok {
		return ShownNot, ""
	}
	if e.Write {
		if c := strings.Join(lines, "\n"); wire.TextSum(c) != e.ContentSum && wire.TextSum(c+"\n") != e.ContentSum {
			return ShownNot, ""
		}
		return ShownWhole, strings.Join(body, "\n")
	}
	// One run of removed lines, then added ones, among unchanged lines.
	var removed, added []string
	runs := 0
	for i, m := range marks {
		if m != ' ' && (i == 0 || marks[i-1] == ' ') {
			runs++
		}
		switch {
		case m == '-' && len(added) > 0:
			return ShownNot, ""
		case m == '-':
			removed = append(removed, lines[i])
		case m == '+':
			added = append(added, lines[i])
		}
	}
	// Whole lines, each with its newline: an edit that ends at one
	// removes or keeps it.
	r, a := strings.Join(removed, "\n")+"\n", ""
	if len(added) > 0 {
		a = strings.Join(added, "\n") + "\n"
	}
	if runs != 1 || len(removed) == 0 || !replaces(r, a, e) {
		return ShownNot, ""
	}
	return ShownWhole, strings.Join(body, "\n")
}

// replaces reports whether a is r with the old text of e, found once in
// r, replaced by its new text: whatever r and a share before and after.
func replaces(r, a string, e wire.FileEdit) bool {
	for p := 0; p+e.OldLen <= len(r) && p <= len(a); p++ {
		q := len(r) - p - e.OldLen
		if p > 0 && r[p-1] != a[p-1] {
			break
		}
		if len(a)-p-q != e.NewLen || q < 0 || r[p+e.OldLen:] != a[len(a)-q:] {
			continue
		}
		old, new := r[p:p+e.OldLen], a[p:len(a)-q]
		if wire.TextSum(old) == e.OldSum && wire.TextSum(new) == e.NewSum && strings.Count(r, old) == 1 {
			return true
		}
	}
	return false
}

// ClaudeChange is the change drawn in Claude Code's file dialog on screen
// and the path above it, for comparing with what a person was shown.
func ClaudeChange(screen string) (path, change string, ok bool) {
	_, above, body, ok := claudeFenced(screen)
	if !ok || len(above) < 2 {
		return "", "", false
	}
	return CleanLine(above[len(above)-1]), strings.Join(body, "\n"), true
}

// claudeEditLines reads the drawn rows of a change back into its lines
// and their marks. A row cut at the pane's edge goes on in the next row,
// whose number column is blank; spaces it lost at its end are put back,
// since only a full row is cut. Anything else is not read.
func claudeEditLines(body []string, width int, create bool) (lines []string, marks []byte, ok bool) {
	numbered, more := editRow, editMore
	if create {
		numbered, more = createRow, createMore
	}
	prefix, next := 0, 1
	for i, row := range body {
		if m := numbered.FindStringSubmatch(row); m != nil {
			if prefix != 0 && len(m[1]) != prefix {
				return nil, nil, false
			}
			prefix = len(m[1])
			mark, text := byte(' '), m[2]
			if create {
				// A new file is numbered from one without gaps.
				if n, _ := strconv.Atoi(strings.TrimSpace(m[1])); n != next {
					return nil, nil, false
				}
				next++
			} else if m[2] != "" {
				mark, text = m[2][0], m[3]
			}
			lines, marks = append(lines, text), append(marks, mark)
			continue
		}
		m := more.FindStringSubmatch(row)
		if m == nil || len(lines) == 0 || len(m[1]) != prefix+1 || len(body[i-1]) > width {
			return nil, nil, false
		}
		text := m[2]
		if !create {
			if m[2][0] != marks[len(marks)-1] {
				return nil, nil, false
			}
			text = m[3]
		}
		lines[len(lines)-1] += strings.Repeat(" ", width-len(body[i-1])) + text
	}
	return lines, marks, len(lines) > 0
}
