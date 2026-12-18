package session

import (
	"regexp"
	"strings"

	"github.com/gettogo/togo/helper/internal/detect"
)

// ListedBy returns the command check for an agent whose own list of
// command completions draws its rows in the shape list (a regexp whose
// first group is the command a row offers, empty on a row that wraps a
// description; recorded from the agent's screen). Under a typed command
// such a list may stand in place of what stood under the line before
// (underSame); without a shape, nothing may.
func (c *TypedCheck) ListedBy(list *regexp.Regexp) *TypedCheck {
	x := *c.ForCommand()
	x.list = list
	return &x
}

// changingRows are rows an agent redraws by itself under its input
// line, each a shape taken from a recording of that agent: a row in one
// of them may differ between the screen before typing and the one after
// it, as long as both match the same shape. Rows are read as captured,
// runs of spaces folded.
var changingRows = map[string][]*regexp.Regexp{
	// Claude Code swaps its mode row for a hint once a paste is folded
	// (testdata/typed/claude-fold-before.txt, -after.txt).
	"claude": {regexp.MustCompile(`^(⏵⏵ don't ask on \(shift\+tab to cycle\)|paste again to expand)$`)},
}

// underSame reports whether what stands under row at of a screen (lines
// as captured) is what stood under the live line on the screen before
// typing: row for row, box sides and all, in the same order and at the
// same place relative to the line, blank rows at the screen's end aside.
// The rows taken for the earlier chrome must hold no prompt row, and the
// row over the text must be the one that stood over the line: then the
// line is the one that was live, not an echo above it, nor moved.
// The recorded editor edges can resize (resizedEdge), and rows the agent
// redraws by itself may differ in their recorded shape (changingRows); under a typed command, the agent's own list may stand
// in place of the chrome (listUnder). Anything else added, removed,
// moved or changed under the text means it is not the live draft.
func (c *TypedCheck) underSame(lines, rows []string, at, above int) bool {
	if c.listOn() {
		if ok, isList := c.listUnder(lines[at+1:], rows, above); isList {
			return ok
		}
	}
	before := flatRows(c.lines)
	under := trimEnd(flatRows(lines[at+1:]))
	if len(trimEnd(before)) == 0 {
		// No earlier screen: the text stands alone, at the top.
		return len(under) == 0 && above < 0
	}
	// Equal neighbours alone would also identify a status row replaced
	// by the text, even if the real draft inside the editor changed.
	now := flatRows(lines)
	if k := c.editorLine(before, above < 0); k >= 0 {
		return k+1+len(under) <= len(before) && len(trimEnd(before[k+1:])) == len(under) &&
			c.lineAt(before, k, under, now, above)
	}
	// k is the earlier screen's line: the chrome under it, then only
	// blank rows. Where blank rows end that screen, the line may be one
	// of them (a pane that shows its input on the row after its output).
	for k := len(before) - 1 - len(under); k >= 0; k-- {
		if end := k + 1 + len(under); end < len(before) && before[end] != "" {
			return false // a row under the chrome that the text's screen lacks
		}
		if c.lineAt(before, k, under, now, above) {
			return true
		}
	}
	return false
}

// editorLine locates the earlier input independently of the text
// sought. Return -1 for an unmarked pane with no known frame.
func (c *TypedCheck) editorLine(before []string, clipped bool) int {
	for _, d := range c.drafts {
		if promptRow(c.lines[d.row]) {
			return d.row
		}
	}
	// OpenCode and Kilo centre a heavy bar in an idle pane: padding,
	// input, padding, model, bottom edge. The model row also has a bar.
	if c.draws("opencode", "opencode2", "kilo") {
		for end := len(before) - 1; end >= 4; end-- {
			if strings.HasPrefix(before[end], "╹▀") && strings.HasPrefix(before[end-1], "┃") &&
				before[end-2] == "┃" && strings.HasPrefix(before[end-3], "┃") && before[end-4] == "┃" {
				return end - 3
			}
		}
	}
	// Pi and Amp draw empty space between rules or box edges. Typing
	// starts in the first empty row. When the top scrolled away, only
	// the end against the closing edge is still visible (amp-fold).
	if c.draws("pi", "amp") && len(c.drafts) > 0 {
		end := c.drafts[0].row
		if edgeRow(c.rows[end]) {
			start := end
			for start > 0 && c.rows[start-1] == "" {
				start--
			}
			if start > 0 && start < end && edgeRow(c.rows[start-1]) {
				if clipped {
					return end - 1
				}
				return start
			}
		}
	}
	return -1
}

// lineAt reports whether row k of the earlier screen (before, its rows
// with spaces folded) was the line the text now stands on: under it, row
// for row, what stands under the text, with no prompt row among them,
// and over it the row that stands over the text (rows, the screen now).
// Text whose start is out of view has no row over it; then row k must at
// least be no edge (an editor's frame does not hold its line) and stand
// above the earlier screen's last row, not in the blank rows under it.
func (c *TypedCheck) lineAt(before []string, k int, under, rows []string, above int) bool {
	edge := c.resizedEdge(before, k, under, rows, above)
	for i, row := range under {
		if was := before[k+1+i]; row != was && !c.changing(row, was) && i != edge {
			return false
		}
		if promptRow(c.lines[k+1+i]) {
			return false // an input line stood there: the match is an echo
		}
	}
	if above < 0 {
		return !edgeRow(verifyRow(c.lines[k])) && k < len(trimEnd(before))
	}
	// Only the paired rules immediately around Claude's input resize
	// together. OpenCode's top padding must still match exactly.
	return k >= 1 && (rows[above] == before[k-1] || edge == 0)
}

// resizedEdge returns the one row under the input whose width may
// differ, or -1. A plain rule alone proves nothing about its owner:
// it can be another line of the draft or a meter in the status area.
// Require the recorded editor on both screens, including the input
// mark. A clipped screen cannot prove a resize.
func (c *TypedCheck) resizedEdge(before []string, k int, under, rows []string, above int) int {
	if k < 1 || above < 0 || above+1 >= len(rows) {
		return -1
	}
	marked := func(row, mark string) bool {
		return row == mark || strings.HasPrefix(row, mark+" ")
	}
	// Padding, input, padding, model, lower edge. lineAt compares the
	// padding and the entire model row independently.
	if c.draws("opencode", "opencode2", "kilo") && len(under) >= 3 &&
		before[k-1] == "┃" && marked(before[k], "┃") && marked(rows[above+1], "┃") &&
		under[0] == "┃" && strings.HasPrefix(under[1], "┃ ") &&
		ruleShape(before[k+3]) == "╹▀" && ruleShape(under[2]) == "╹▀" {
		return 2
	}
	// Claude's top and bottom must have the same width on each
	// screen. The prompt can wrap between them after the paste.
	if c.draws("claude") && len(under) >= 1 &&
		marked(before[k], "❯") && marked(rows[above+1], "❯") &&
		before[k-1] == before[k+1] && rows[above] == under[0] &&
		ruleShape(before[k-1]) == "─" && ruleShape(under[0]) == "─" {
		return 0
	}
	return -1
}

// ruleShape names only the two recorded rules. No other caps or
// mixed fills are interchangeable, even if the row looks like a box.
func ruleShape(row string) string {
	if rest, ok := strings.CutPrefix(row, "╹▀▀▀"); ok && strings.Trim(rest, "▀") == "" {
		return "╹▀"
	}
	if rest, ok := strings.CutPrefix(row, "───"); ok && strings.Trim(rest, "─") == "" {
		return "─"
	}
	return ""
}

// flatRow reads a row as captured with its runs of spaces folded: box
// sides stay, so an empty box row is not a blank one.
func flatRow(line string) string { return strings.Join(strings.Fields(line), " ") }

func flatRows(lines []string) []string {
	out := make([]string, len(lines))
	for i, l := range lines {
		out[i] = flatRow(l)
	}
	return out
}

// listUnder reads rows under a typed command as the agent's own list:
// rows of the earlier chrome directly under the line (omp's Claude theme
// keeps its frame's closing rule), then the list in its recorded shape,
// contiguous to the screen's end, its first row offering a command that
// begins with the typed one. isList says the rows have a list at all;
// ok, that it is the list of this command, under the live line.
func (c *TypedCheck) listUnder(under, rows []string, above int) (ok, isList bool) {
	under = trimEndLines(under)
	first := -1
	for i, l := range under {
		if c.list.MatchString(l) {
			first = i
			break
		}
	}
	if first < 0 {
		return false, false
	}
	line := -1 // the earlier screen's live line
	for i := len(c.lines) - 1; i >= 0 && line < 0; i-- {
		if draftLine(c.lines[i]) {
			line = i
		}
	}
	if line < 0 || line+first >= len(c.lines) {
		return false, true
	}
	for i, l := range under[:first] {
		if flatRow(l) != flatRow(c.lines[line+1+i]) {
			return false, true
		}
	}
	name := strings.TrimPrefix(strings.Fields(c.typed)[0], "/")
	for i, l := range under[first:] {
		m := c.list.FindStringSubmatch(l)
		if m == nil || i == 0 && (m[1] == "" || !strings.HasPrefix(m[1], name)) {
			return false, true
		}
	}
	return above < 0 || line >= 1 && rows[above] == c.rows[line-1], true
}

// listOn reports a command check with the agent's list shape and a
// command typed: only then may a list stand under the line.
func (c *TypedCheck) listOn() bool {
	f := strings.Fields(c.typed)
	return c.cmd && c.list != nil && len(f) > 0 && len(f[0]) > 1 && strings.HasPrefix(f[0], "/")
}

// changing reports two rows the agent redraws by itself: both match the
// same recorded shape of this agent's (any agent's, for a command the
// user named).
func (c *TypedCheck) changing(now, was string) bool {
	for agent, shapes := range changingRows {
		if !c.draws(agent) {
			continue // a command the user named may be any agent
		}
		for _, re := range shapes {
			if re.MatchString(now) && re.MatchString(was) {
				return true
			}
		}
	}
	return false
}

// dialogShown reports a dialog anywhere on screen. The rows of the
// agent's own command list, in their recorded shape, are left out: a
// list of commands reads like a list of options.
func (c *TypedCheck) dialogShown(screen string) bool {
	lines := strings.Split(verifyCSI.ReplaceAllString(screen, ""), "\n")
	if c.listOn() {
		kept := lines[:0:0]
		for _, l := range lines {
			if !c.list.MatchString(strings.TrimRight(l, " ")) {
				kept = append(kept, l)
			}
		}
		lines = kept
	}
	_, ok := detect.Dialog(strings.Join(lines, "\n"))
	return ok
}

// trimEnd drops the blank rows at the end of rows: room under the
// screen's last row, not rows of it.
func trimEnd(rows []string) []string {
	for len(rows) > 0 && rows[len(rows)-1] == "" {
		rows = rows[:len(rows)-1]
	}
	return rows
}

// trimEndLines is trimEnd for rows as captured, with their spaces.
func trimEndLines(lines []string) []string {
	for len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) == "" {
		lines = lines[:len(lines)-1]
	}
	out := make([]string, len(lines))
	for i, l := range lines {
		out[i] = strings.TrimRight(l, " ")
	}
	return out
}
