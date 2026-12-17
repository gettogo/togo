package session

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/gettogo/togo/helper/internal/detect"
	"github.com/gettogo/togo/helper/internal/wire"
)

// WithheldError means typed text was not submitted: the pane's screen gave
// no ground to press Enter. Message says what was seen and what was left
// in the pane, in words the app can show. It never quotes the text.
type WithheldError struct {
	Message string
	// Typed says the text is in the pane's input without Enter; false,
	// nothing was typed.
	Typed bool
	// Err is the failed read behind it, if there was one.
	Err error
}

func (e *WithheldError) Error() string { return e.Message }

// Unwrap returns the failed read, so a session that is gone still reads
// as not found.
func (e *WithheldError) Unwrap() error { return e.Err }

// Why a screen does not count as showing typed text. Each reads as a
// clause, and none quotes the text.
var (
	errTypedNotShown = errors.New("the screen does not show the typed text")
	errTypedInPart   = errors.New("the screen shows the typed text only in part, or joined to other text")
	errTypedBefore   = errors.New("the screen shows the typed text only where it already stood before it was typed")
	errDialogShown   = errors.New("the screen shows a dialog")
)

// TypedCheck is the one rule for pressing Enter after typing: the screen
// must show the whole text, where the screen ahead of typing did not.
//
// The text counts as shown on a row it ends, with every line of it on the
// rows above in order (an input that wraps a line draws it over several
// rows; one that joins a paste's lines draws them as one). What stands
// before the text on its first row must be the input's own mark: nothing,
// a row the earlier screen had (an empty input line, or the draft the text
// was added to), or a mark without letters or digits that started an
// earlier row (an empty line showing a placeholder). Text with nothing
// before it must begin right under a row the earlier screen had, its
// editor's edge, not under another line of a draft. A row that merely
// ends like the text, such as a dialog's option or another draft, has
// something else there and does not count. Nor does a row that read the
// same before typing (an earlier turn): the text must show on more rows
// than it did.
//
// An agent that folds a paste draws a badge for it. The badge counts only
// for the agent that draws it, and only with the count this text gives.
// An editor that has scrolled, or text taller than the screen, shows the
// end of the text from its frame's top edge, or the screen's top, down:
// that counts from tailRows rows on, each of them read.
type TypedCheck struct {
	agent  string
	typed  string
	forms  [][]string
	before map[string]bool
	words  map[string]bool
	had    int
}

// NewTypedCheck starts a check from the capture taken before typed went
// into the pane of agent (the session's agent or its adapter's name).
func NewTypedCheck(agent, before, typed string) *TypedCheck {
	c := &TypedCheck{agent: agent, typed: typed, before: map[string]bool{}}
	if lines := typedLines(typed); len(lines) == 1 {
		c.forms = [][]string{lines}
	} else if len(lines) > 1 {
		var joined []string
		for _, l := range lines {
			if l != "" {
				joined = append(joined, l)
			}
		}
		c.forms = [][]string{lines, {strings.Join(joined, " ")}}
	}
	rows := verifyRows(before)
	for _, row := range rows {
		c.before[row] = true
	}
	c.had, _ = c.count(rows)
	return c
}

// Verify reports whether screen, captured after typing, lets Enter be
// pressed: it shows no dialog, and it shows the typed text (Shown). The
// error says what the screen shows instead.
func (c *TypedCheck) Verify(screen string) error {
	if _, dialog := detect.Dialog(verifyCSI.ReplaceAllString(screen, "")); dialog {
		return errDialogShown
	}
	return c.Shown(screen)
}

// Shown reports whether screen shows the typed text where the screen
// ahead of typing did not. A caller that types a command into an input
// that then offers its commands uses it in place of Verify: that list can
// read as a dialog.
func (c *TypedCheck) Shown(screen string) error {
	_, err := c.Where(screen)
	return err
}

// Where is Shown that also returns the lowest row of screen the typed
// text ends on: the input line sits below an earlier echo of the same
// text.
func (c *TypedCheck) Where(screen string) (int, error) {
	rows := verifyRows(screen)
	switch n, at := c.count(rows); {
	case n > c.had:
		return at, nil
	case n > 0:
		return -1, errTypedBefore
	case c.inPart(rows):
		return -1, errTypedInPart
	}
	return -1, errTypedNotShown
}

// DrawnUnder reports whether screen draws something under the typed text
// that the screen ahead of typing did not have: a list of completions, or
// a dialog over the input. A row counts as new by its words, so a status
// line whose numbers moved does not. A screen that does not show the text
// has nothing under it.
func (c *TypedCheck) DrawnUnder(screen string) bool {
	rows := verifyRows(screen)
	n, at := c.count(rows)
	if n == 0 {
		return false
	}
	if c.words == nil {
		c.words = map[string]bool{}
		for row := range c.before {
			for _, w := range rowWords(row) {
				c.words[w] = true
			}
		}
	}
	for _, row := range rows[at+1:] {
		for _, w := range rowWords(row) {
			if !c.words[w] {
				return true
			}
		}
	}
	return false
}

// VerifyTypedLine reports whether line, an agent's input line read off
// the screen without its mark, holds typed in full and nothing else.
func VerifyTypedLine(line, typed string) error {
	return NewTypedCheck("", "", typed).Shown(line)
}

// count returns how many rows the typed text ends on, and the lowest.
func (c *TypedCheck) count(rows []string) (n, lowest int) {
	lowest = -1
	for i := range rows {
		if c.endsAt(rows, i) {
			n++
			lowest = i
		}
	}
	return n, lowest
}

func (c *TypedCheck) endsAt(rows []string, i int) bool {
	for _, lines := range c.forms {
		if mark, above, ok := c.endsDraft(rows, i, lines); ok && c.marks(mark, rows, above) {
			return true
		}
	}
	return len(c.forms) > 0 && c.folded(rows, i)
}

// tailRows is how many rows of the text's end must be read before its
// start may be out of view with no mark saying so.
const tailRows = 4

// endsDraft reports whether lines end on rows[i] with each line on the
// rows above the next. It returns what stands before the first line on
// its row, and the row above that one, -1 when the text's start is out of
// view. A line may be wrapped over several rows, each a piece of it from
// the row's first character to its last; a wrap at a space drops the
// space. Only the first line may have something before it.
func (c *TypedCheck) endsDraft(rows []string, i int, lines []string) (mark string, above int, ok bool) {
	read := 0
	for k := len(lines) - 1; k >= 0; k-- {
		want := lines[k]
		for {
			if i < 0 {
				return "", -1, read >= tailRows // the rest is above the screen
			}
			row := rows[i]
			head, whole := strings.CutSuffix(row, want)
			if want == "" {
				whole = row == ""
			}
			if !whole && (want == "" || row == "" || !strings.HasSuffix(want, row)) {
				return "", -1, c.hiddenAbove(row, read)
			}
			i--
			read++
			if whole {
				mark = verifyRow(head)
				break
			}
			want = strings.TrimRight(want[:len(want)-len(row)], " ")
		}
		if k > 0 && mark != "" {
			return "", -1, false
		}
	}
	return mark, i, true
}

// hiddenAbove reports whether row, the first one that is not the text's,
// stands where an editor has scrolled the rest of the text out of view:
// with tailRows rows read, the frame's top edge.
func (c *TypedCheck) hiddenAbove(row string, read int) bool {
	return read >= tailRows && frameEdge.MatchString(row)
}

// frameEdge is a row that starts as a frame's top edge or a rule does. The
// rule may carry a note: Pi writes "─── ↑ 3 more ───" over the rows it
// hides, Amp the model's name on its frame.
var frameEdge = regexp.MustCompile(`^[╭┌┏╔]?[─━═]{3}`)

// marks reports whether mark, what a row holds before the typed text, is
// the input's own, with rows[above] the row over the text's first: see
// TypedCheck.
func (c *TypedCheck) marks(mark string, rows []string, above int) bool {
	if mark == "" {
		return above < 0 || c.before[rows[above]]
	}
	if c.before[mark] {
		return true
	}
	if strings.ContainsFunc(mark, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }) {
		return false
	}
	for row := range c.before {
		if strings.HasPrefix(row, mark+" ") {
			return true
		}
	}
	return false
}

// inPart reports a screen that holds the end of the typed text without
// showing the text: on a row with other text, or with lines missing.
func (c *TypedCheck) inPart(rows []string) bool {
	if len(c.forms) == 0 {
		return false
	}
	lines := c.forms[0]
	last := lines[len(lines)-1]
	for _, row := range rows {
		// The last line on a row with more, or the row a wrapped line
		// ends on.
		if strings.Contains(row, last) || len(row) >= min(len(last), 8) && strings.HasSuffix(last, row) {
			return true
		}
	}
	return false
}

// Fold badges, as the agents that fold a paste draw them at the end of the
// input's row: Pi 0.73.1 "[paste #N +L lines]" or "[paste #N C chars]",
// Claude Code 2.1.347 "[Pasted text #N +L lines]", OpenCode 2.2.5
// "[Pasted ~L lines]" and Mistral Vibe 3.1.0 "[Pasted C characters]". omp
// 19.7.1 draws "📄 #N" there and the count on the box it opens above the
// line: "╭── 📄 #N ──╮" down to "╰ +L lines ─╯" or "╰ C chars ╯". Pi and
// omp count the paste's rows or its characters, Claude Code its line
// breaks, OpenCode the rows left after trimming it; characters are
// JavaScript string units.
var (
	numberedBadge = regexp.MustCompile(`\[(paste|Pasted text) #[1-9][0-9]*([^\]]*)\]$`)
	tildeBadge    = regexp.MustCompile(`\[Pasted ~([0-9]+) lines\]$`)
	vibeBadge     = regexp.MustCompile(`\[Pasted ([0-9]+) characters\]$`)
	ompBadge      = regexp.MustCompile(`📄 #([1-9][0-9]*)$`)
	ompBoxTop     = regexp.MustCompile(`^╭─+ 📄 #([1-9][0-9]*) ─*╮$`)
	ompBoxEnd     = regexp.MustCompile(`^╰ (\+[0-9]+ lines|[0-9]+ chars) ─*╯$`)
)

// folded reports whether rows[i] ends with the badge this agent draws for
// a folded paste of the typed text, after nothing but the input's mark.
func (c *TypedCheck) folded(rows []string, i int) bool {
	row := rows[i]
	breaks := strings.Count(c.typed, "\n")
	at, fits := 0, false
	if m := numberedBadge.FindStringSubmatchIndex(row); m != nil {
		at = m[0]
		switch kind, count := row[m[2]:m[3]], row[m[4]:m[5]]; {
		case kind == "paste" && c.draws("pi"):
			fits = count == fmt.Sprintf(" +%d lines", breaks+1) || count == fmt.Sprintf(" %d chars", pasteUnits(c.typed))
		case kind == "Pasted text" && c.draws("claude"):
			fits = count == claudeBreaks(breaks)
		}
	} else if m := tildeBadge.FindStringSubmatchIndex(row); m != nil && c.draws("opencode", "opencode2", "kilo") {
		// JavaScript's trim, which the editor uses.
		trimmed := strings.TrimFunc(c.typed, func(r rune) bool { return r == '\ufeff' || r != '\u0085' && unicode.IsSpace(r) })
		at, fits = m[0], row[m[2]:m[3]] == fmt.Sprint(1+strings.Count(trimmed, "\n"))
	} else if m := vibeBadge.FindStringSubmatchIndex(row); m != nil && c.draws("vibe") {
		count := row[m[2]:m[3]]
		at, fits = m[0], count == fmt.Sprint(utf8.RuneCountInString(c.typed)) || count == fmt.Sprint(len(c.typed))
	} else if m := ompBadge.FindStringSubmatchIndex(row); m != nil && c.draws("omp") {
		count := ompBoxCount(rows[:i], row[m[2]:m[3]])
		at, fits = m[0], count == fmt.Sprintf("+%d lines", breaks+1) || count == fmt.Sprintf("%d chars", pasteUnits(c.typed))
	}
	return fits && c.marks(verifyRow(row[:at]), rows, i-1)
}

// draws reports whether the pane's agent is one of agents, whose sign is
// being read. A command the user named may be any of them.
func (c *TypedCheck) draws(agents ...string) bool {
	return c.agent == wire.AgentCustom || slices.Contains(agents, c.agent)
}

// ompBoxCount returns the count omp wrote on the box of paste number n,
// drawn above its input line, or "".
func ompBoxCount(above []string, n string) string {
	for j := len(above) - 1; j >= 0; j-- {
		if top := ompBoxTop.FindStringSubmatch(above[j]); top == nil || top[1] != n {
			continue
		}
		for _, row := range above[j+1:] {
			if end := ompBoxEnd.FindStringSubmatch(row); end != nil {
				return end[1]
			}
		}
		return ""
	}
	return ""
}

func claudeBreaks(breaks int) string {
	switch breaks {
	case 0:
		return ""
	case 1:
		return " +1 line"
	}
	return fmt.Sprintf(" +%d lines", breaks)
}

func pasteUnits(text string) int {
	n := 0
	for _, r := range text {
		n += utf16.RuneLen(r)
	}
	return n
}

// verifyCSI strips the ANSI cursor and colour sequences a raw capture can
// carry, so a screen is compared as the text the user sees.
var verifyCSI = regexp.MustCompile("\x1b\\[[0-9;?]*[ -/]*[@-~]")

// typedLines splits typed into its lines as a captured row shows them,
// without the empty ones a paste starts or ends with.
func typedLines(typed string) []string {
	lines := strings.Split(typed, "\n")
	for i := range lines {
		lines[i] = verifyRow(lines[i])
	}
	for len(lines) > 0 && lines[0] == "" {
		lines = lines[1:]
	}
	for len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

// verifyRows splits a capture into rows and reads each as the user sees it:
// escape sequences gone, box-drawing marks and runs of spaces folded.
func verifyRows(screen string) []string {
	rows := strings.Split(verifyCSI.ReplaceAllString(screen, ""), "\n")
	for i, row := range rows {
		rows[i] = verifyRow(row)
	}
	return rows
}

func verifyRow(line string) string {
	return strings.Join(strings.Fields(strings.Trim(line, "│┃| ")), " ")
}

// rowWords returns a row's words of three letters or more, in lower case:
// what a row says, whatever its numbers and marks are.
func rowWords(row string) []string {
	words := strings.FieldsFunc(strings.ToLower(row), func(r rune) bool { return !unicode.IsLetter(r) })
	n := 0
	for _, w := range words {
		if len([]rune(w)) >= 3 {
			words[n] = w
			n++
		}
	}
	return words[:n]
}
