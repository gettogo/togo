package session

import (
	"errors"
	"regexp"
	"strings"
	"unicode"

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
	errTypedDrawn    = errors.New("the screen draws something under the typed text, so the line below it is not its end")
	errTypedTooLate  = errors.New("reading the terminal took longer than the whole wait for it")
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
// Text whose start an editor clipped counts from tailRows rows of its
// end on, each read, only with that editor's own sign of the clipping: a
// scroll note ("↑ 3 more"), a box's top edge, the agent's own badge, or
// an editor that fills the screen (Pi at a phone's width clips a long
// line at its top with no note). Claude Code's plain frame rule, which
// never clips without its badge, is not such a sign.
//
// The match is the live draft only when what stands under it is, row
// for row and in the same place relative to the line, what stood under
// the live line before typing: the editor's frame, status and hints
// (underSame). The row over the text must be the one over that line, and
// the earlier rows taken for the chrome hold no prompt row. Two things
// may differ: rows an agent redraws by itself, in a shape recorded for
// that agent (changingRows), and, under a typed command, the agent's own
// command list in its recorded shape (ListedBy). Anything else added,
// removed, moved or changed under the text, and a dialog anywhere on the
// screen, holds Enter.
type TypedCheck struct {
	agent  string
	typed  string
	forms  [][]string
	before map[string]bool
	words  map[string]bool
	// lines and rows are the earlier screen, as captured (escapes gone)
	// and as the check reads it: what stood under its live line must
	// stand under the typed text (underSame).
	lines, rows []string
	had         int
	// cmd marks a check for a command typed into an input that may list
	// its completions under the line; the list counts only in the shape
	// list gives. It does not make any row of the earlier screen a mark.
	cmd bool
	// list is the shape of the rows of the agent's own command list
	// (ListedBy); nil, no row under the line is one.
	list *regexp.Regexp
	// drafts are the earlier screen's draft lines: a prompt line or an
	// open box side (see inputDrafts). The mark of the typed text's
	// first row must be one of theirs.
	drafts []draftRegion
}

// ForCommand returns the check for a command typed into an input that
// may list its completions under the line. Without the list's recorded
// shape (ListedBy) it holds what stands under the line to the same rule
// as any text; a dialog anywhere on the screen holds Enter (DialogOver).
func (c *TypedCheck) ForCommand() *TypedCheck {
	x := *c
	x.cmd = true
	return &x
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
	lines := strings.Split(verifyCSI.ReplaceAllString(before, ""), "\n")
	rows := verifyRows(before)
	for _, row := range rows {
		c.before[row] = true
	}
	c.drafts = inputDrafts(lines, rows)
	c.lines, c.rows = lines, rows
	c.had, _, _ = c.count(rows)
	return c
}

// Verify reports whether screen, captured after typing, lets Enter be
// pressed: it shows no dialog, and it shows the typed text (Shown). The
// error says what the screen shows instead. A dialog anywhere, over the
// line or under it, holds Enter; the rows of the agent's own command
// list, in their recorded shape, are not read as one (dialogShown).
func (c *TypedCheck) Verify(screen string) error {
	if c.dialogShown(screen) {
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
// text. A match counts only in the active editor: what stands under it
// is what stood under the live line before typing (underSame).
func (c *TypedCheck) Where(screen string) (int, error) {
	lines := strings.Split(verifyCSI.ReplaceAllString(screen, ""), "\n")
	rows := verifyRows(screen)
	n, at, above := c.count(rows)
	switch {
	case n > 0 && n <= c.had:
		return -1, errTypedBefore
	case n > 0 && !c.underSame(lines, rows, at, above):
		return -1, errTypedDrawn
	case n > 0:
		return at, nil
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
	n, at, _ := c.count(rows)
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

// count returns how many rows the typed text ends on, the lowest, and
// the row above the text that ends there (-1 when its start is out of
// view).
func (c *TypedCheck) count(rows []string) (n, lowest, above int) {
	lowest, above = -1, -1
	for i := range rows {
		if ok, a := c.endsAt(rows, i); ok {
			n++
			lowest, above = i, a
		}
	}
	return n, lowest, above
}

func (c *TypedCheck) endsAt(rows []string, i int) (bool, int) {
	for _, lines := range c.forms {
		if mark, above, ok := c.endsDraft(rows, i, lines); ok && c.marks(mark, rows, above) {
			return true, above
		}
	}
	return len(c.forms) > 0 && c.folded(rows, i), i - 1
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
// stands where this editor has clipped the rest of the text out of
// view: with tailRows rows read, and this editor's own sign of the
// clipping (see TypedCheck). Everyone who does not clip their input that
// way draws a badge or a note instead — Claude Code's plain frame rule
// stands even when nothing is hidden — so on them the rule alone is not
// proof.
func (c *TypedCheck) hiddenAbove(row string, read int) bool {
	if read < tailRows || !frameEdge.MatchString(row) {
		return false
	}
	if scrollNote.MatchString(row) || boxTopEdge.MatchString(row) {
		return true
	}
	return c.agent == wire.AgentCustom || scrollCapable[c.agent]
}

// marks reports whether mark, what a row holds before the typed text,
// stood on the pane's own input line ahead of typing: the draft the text
// was added to ("╰─" then "/login", so "╰─ /login" reads the whole of
// it), or the mark (or placeholder) that line started with — its prompt
// with the hint swapped for a completion or a placeholder keeps the
// line's own opening. An output row that reads like the prompt's sign
// proves nothing: "summary" is not ">", and letters stand where the
// draft's words would have. rows[above] is the row over the text's
// first: an unmarked row counts when that row stood before, as a fresh
// row of a growing draft does.
func (c *TypedCheck) marks(mark string, rows []string, above int) bool {
	if mark == "" {
		return above < 0 || c.before[rows[above]]
	}
	sign := !strings.ContainsFunc(mark, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) })
	for _, d := range c.drafts {
		// A placeholder's words before the text are text in the line:
		// only a mark of signs may stand for the line's opening.
		if d.text == mark || sign && strings.HasPrefix(d.text, mark+" ") {
			return true
		}
	}
	return false
}

// ErrDialogOverInput says a modal stands over the line the text was
// typed into: the next key, Enter included, goes to the modal.
var ErrDialogOverInput = errors.New("a dialog stands over the input line, where the keys would go to it")

// DialogOver reports such a dialog for a command check: a dialog
// anywhere on the screen, over the line or under it. The rows of the
// agent's own command list, in their recorded shape, are not one. A
// check that is not a command check returns nil, because its Verify
// already reads the whole screen for a dialog.
func (c *TypedCheck) DialogOver(screen string) error {
	if c.cmd && c.dialogShown(screen) {
		return ErrDialogOverInput
	}
	return nil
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
