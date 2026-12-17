package session

import (
	"regexp"
	"strings"
)

// ListedBy returns the command check for an agent whose own list of
// command completions draws its selected row in the shape list (a
// regexp whose first group is the command the row offers, recorded from
// the agent's screen). Only such a row may stand under the typed
// command's line; without a shape, none may.
func (c *TypedCheck) ListedBy(list *regexp.Regexp) *TypedCheck {
	x := *c.ForCommand()
	x.list = list
	return &x
}

// promptUnder reports a prompt row under row at of screen: the last
// prompt row on the screen is the live input, so text on one above it
// stands in an echo, and Enter would send what the lower row holds. A
// command check lets through the one thing that may stand there, the
// selected row of the agent's own command list (listRow).
func (c *TypedCheck) promptUnder(screen string, at int) bool {
	lines := strings.Split(verifyCSI.ReplaceAllString(screen, ""), "\n")
	for _, line := range lines[at+1:] {
		if promptRow(line) && !(c.cmd && c.listRow(line)) {
			return true
		}
	}
	return false
}

// listRow reports a row, as captured, in the recorded shape of the
// agent's command list, offering a command that begins with the typed
// one: "/log" under which omp lists "❯ ⤵  login   Login: choose
// provider   █". Its mark, the command's place right after the list's
// sign, the gap before the description and the list's scroll bar are
// the shape; a sentence that names the command, or a row with another
// prompt mark, is none of it. A row that cannot be told from an input
// line is taken for one.
func (c *TypedCheck) listRow(line string) bool {
	fields := strings.Fields(c.typed)
	if c.list == nil || len(fields) == 0 || !strings.HasPrefix(fields[0], "/") || len(fields[0]) < 2 {
		return false
	}
	m := c.list.FindStringSubmatch(strings.TrimRight(line, " "))
	return len(m) > 1 && strings.HasPrefix(m[1], fields[0][1:])
}

// listed reports a command check whose text is a command: only a
// command opens the list its exception is for. Other text typed under
// a command check (a prompt typed over a suggestion) has rows under its
// line judged as any reply's are.
func (c *TypedCheck) listed() bool {
	return c.cmd && strings.HasPrefix(strings.TrimSpace(c.typed), "/")
}

// underLine returns the rows, as the check reads them, that the screen
// ahead of typing drew under its live line (its lowest draft line): the
// editor's frame, status and hints. A screen with no draft line gives
// all its rows, which is what it showed of itself.
func underLine(lines, rows []string, all map[string]bool) map[string]bool {
	for i := len(lines) - 1; i >= 0; i-- {
		if draftLine(lines[i]) {
			under := map[string]bool{}
			for _, r := range rows[i+1:] {
				under[r] = true
			}
			return under
		}
	}
	return all
}
