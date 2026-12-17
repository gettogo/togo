package session

import "strings"

// promptUnder reports a prompt row under row at of screen: the last
// prompt row on the screen is the live input, so text on one above it
// stands in an echo, and Enter would send what the lower row holds. A
// command check lets through the one thing that may stand there, the
// list of suggestions the input opened under its line (listRow).
func (c *TypedCheck) promptUnder(screen string, at int) bool {
	lines := strings.Split(verifyCSI.ReplaceAllString(screen, ""), "\n")
	rows := verifyRows(screen)
	for i := at + 1; i < len(lines); i++ {
		if promptRow(lines[i]) && !(c.cmd && c.listRow(rows, at, rows[i])) {
			return true
		}
	}
	return false
}

// listRow reports a prompt-marked row under the line that belongs to the
// input's own list of suggestions, not to another input line. Another
// input line opens with the input's own mark (omp's "╰─ other" under
// "╰─ review"); a list marks its chosen entry with a sign of its own
// (omp's "❯ ⤵ login" under "╰─ /log"). Where the list shares the
// input's mark (omp's Claude theme: "❯ ⬢ model" under "❯ /mo"), its
// row names a command that the typed command begins.
func (c *TypedCheck) listRow(rows []string, at int, row string) bool {
	mark := firstField(row)
	own := firstField(rows[at]) == mark
	for _, d := range c.drafts {
		own = own || promptMark.MatchString(d.text) && firstField(d.text) == mark
	}
	return !own || c.listsCommand(row)
}

func firstField(row string) string {
	if f := strings.Fields(row); len(f) > 0 {
		return f[0]
	}
	return ""
}

// listsCommand reports a row of the list a command opened under its
// line: the typed text is a command, and the row, past its first mark,
// names a command that begins with it ("/mo" lists "❯ ⬢ model").
// Another input line holds other words.
func (c *TypedCheck) listsCommand(row string) bool {
	fields := strings.Fields(c.typed)
	if len(fields) == 0 || !strings.HasPrefix(fields[0], "/") || len(fields[0]) < 2 {
		return false
	}
	name := fields[0][1:]
	words := strings.Fields(row)
	for _, w := range words[min(1, len(words)):] {
		if strings.HasPrefix(strings.TrimPrefix(w, "/"), name) {
			return true
		}
	}
	return false
}
