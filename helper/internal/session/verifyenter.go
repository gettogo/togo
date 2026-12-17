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
	errTypedDrawn    = errors.New("the screen draws something under the typed text, so the line below it is not its end")
	errTypedTooLate  = errors.New("reading the screen took longer than the whole wait for it")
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
// The match is the live draft only when nothing stands under it that the
// editor did not draw ahead of typing: rows the earlier screen drew too
// (its bottom edge, its status block moved down or with its numbers
// changed), blank rows, and anything under an edge that closed the
// editor before (an agent shows its hints under its frame, outside the
// editor). A fresh input line or new words under the match mean the
// agent drew below the draft, so the match stands in an echo above the
// live line. ForCommand carries the one case where rows under the line
// are expected — a command's own completion list, whose keys the caller
// closes or re-reads first — and with it a dialog counts against Enter
// only when it stands at or above the draft, where the modal, not the
// input, would take the keys.
type TypedCheck struct {
	agent  string
	typed  string
	forms  [][]string
	before map[string]bool
	words  map[string]bool
	had    int
	// cmd exempts the check from the rows-under-the-draft rule: it is
	// for text typed into an input that keeps its own list under the
	// line (a slash command's completions), where the caller closes the
	// list or reads it again before a repeated Enter. It does not make
	// any row of the earlier screen a mark.
	cmd bool
	// drafts are the earlier screen's draft lines: a prompt line or an
	// open box side (see inputDrafts). The mark of the typed text's
	// first row must be one of theirs.
	drafts []draftRegion
}

// ForCommand returns the check for text typed into an input that lists
// its own commands under the line (a slash command's completions): rows
// drawn under the draft are that list, which its caller closes or reads
// again before Enter, and a dialog counts against Enter only when its
// rows stand at or above the draft's row — a modal over the input takes
// the keys; a list under the line cannot have taken what the input
// already holds.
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
	c.had, _ = c.count(rows)
	return c
}

// Verify reports whether screen, captured after typing, lets Enter be
// pressed: it shows no dialog, and it shows the typed text (Shown). The
// error says what the screen shows instead. For a command check, only a
// dialog at or above the draft's row counts: the completion list the
// command itself opened stands under the line and takes the keys only
// if the line is not holding the command — its own reader (DialogOver,
// DrawnUnder) judges that from the same rows.
func (c *TypedCheck) Verify(screen string) error {
	if _, dialog := detect.Dialog(verifyCSI.ReplaceAllString(screen, "")); dialog {
		if c.cmd {
			if at, why := c.Where(screen); why == nil && !c.dialogAtOrAbove(screen, at) {
				return c.Shown(screen)
			}
		}
		return errDialogShown
	}
	return c.Shown(screen)
}

// dialogAtOrAbove reports whether the screen's dialog covers the rows
// down to row at: its title stands at or above there.
func (c *TypedCheck) dialogAtOrAbove(screen string, at int) bool {
	lines := strings.Split(verifyCSI.ReplaceAllString(screen, ""), "\n")
	if at >= len(lines) {
		at = len(lines) - 1
	}
	_, ok := detect.Dialog(strings.Join(lines[:at+1], "\n"))
	return ok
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
// text. A match counts only in the active editor (see TypedCheck); a
// command check skips the rows-under rule (ForCommand).
func (c *TypedCheck) Where(screen string) (int, error) {
	rows := verifyRows(screen)
	n, at := c.count(rows)
	switch {
	case n > 0 && !c.cmd && !c.chromeOk(rows, at):
		return -1, errTypedDrawn
	case n > c.had:
		return at, nil
	case n > 0:
		return -1, errTypedBefore
	case c.inPart(rows):
		return -1, errTypedInPart
	}
	return -1, errTypedNotShown
}

// chromeOk reports whether what stands under rows[at] is the editor's
// own chrome, not what it drew after typing (see TypedCheck). A row the
// earlier screen drew (its edge, its status block moved down or with
// its numbers changed) is chrome; a blank row is room the editor had;
// a row whose words are all ones the earlier screen said is that block
// with its numbers moved. An edge the earlier screen drew closes the
// editor there: what stands under it is outside — the agent's hints,
// its mode row — and says nothing about the line. A fresh input line
// under the match is a line the agent started below the echo, new words
// are its answer; either way the match stands above the live line, in
// an echo, not in it.
func (c *TypedCheck) chromeOk(rows []string, at int) bool {
	for _, row := range rows[at+1:] {
		if edgeRow(row) {
			if c.before[row] {
				return true // the frame that closed the editor before
			}
			continue // a new edge above a clipped head
		}
		if row == "" || c.before[row] {
			continue // room the editor had, or chrome it drew there too
		}
		if draftLine(row) {
			return false // a fresh input line stands under the match
		}
		if !c.wordsKnown(row) {
			return false // new words: the agent's answer, not the draft
		}
	}
	return true
}

// wordsKnown reports that every word of the row (three letters or more,
// in lower case) is one the earlier screen said somewhere: the row
// changed only its numbers and marks, so the editor drew it before too.
func (c *TypedCheck) wordsKnown(row string) bool {
	if c.words == nil {
		c.words = map[string]bool{}
		for r := range c.before {
			for _, w := range rowWords(r) {
				c.words[w] = true
			}
		}
	}
	words := rowWords(row)
	if len(words) == 0 {
		return false // a row of signs only says something the screen never said
	}
	for _, w := range words {
		if !c.words[w] {
			return false
		}
	}
	return true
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
	for _, d := range c.drafts {
		if d.text == mark || strings.HasPrefix(d.text, mark+" ") {
			return true
		}
	}
	return false
}

// ErrDialogOverInput says a modal stands over the line the text was
// typed into: the next key, Enter included, goes to the modal.
var ErrDialogOverInput = errors.New("a dialog stands over the input line, where the keys would go to it")

// DialogOver reports such a dialog for a command check: a modal whose
// rows stand at or above the row the typed text ends on. A completion
// list under the line is not one; a check that is not a command check
// returns nil, because its Verify already reads the whole screen for a
// dialog.
func (c *TypedCheck) DialogOver(screen string) error {
	if !c.cmd {
		return nil
	}
	at, why := c.Where(screen)
	if why != nil || at < 0 {
		return nil
	}
	lines := strings.Split(verifyCSI.ReplaceAllString(screen, ""), "\n")
	if at+1 > len(lines) {
		at = len(lines) - 1
	}
	if _, ok := detect.Dialog(strings.Join(lines[:at+1], "\n")); ok {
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

// verifyRow reads one row as the user sees it: an editor's box sides
// come off only when the row opens with one (Amp's and omp's rows read
// "│ … │"), runs of spaces fold to one, and trailing space goes. A pipe
// standing after a prompt line's text ("> draft |") was drawn on the
// line, not as a box side: it stays, so a line that grew a sign after
// the typed text does not read as the text alone.
func verifyRow(line string) string {
	if strings.HasPrefix(line, "│") || strings.HasPrefix(line, "┃") {
		line = strings.TrimLeft(line, "│┃ ")
		line = strings.TrimRight(line, "│┃ ")
	}
	return strings.Join(strings.Fields(line), " ")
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
