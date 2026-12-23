package approval

import (
	"regexp"
	"slices"
	"strings"

	"github.com/gettogo/togo/helper/internal/panelock"
)

// Why several choices stop short of the key that sends them.
const (
	tickOther   = "The terminal does not show these choices, and only these, as picked; finish in the terminal"
	reviewOther = "The terminal does not list this answer, and only this one, before sending; nothing was submitted. Finish in the terminal"
	noDigit     = "This choice has no key of its own; answer it in the terminal"
)

// sendable says before the first key why an answer cannot be given whole:
// cur is the dialog as it shows the first question.
func sendable(cur dialog, answers []AskAnswer) error {
	switch {
	case cur.draft:
		return &AskError{fieldHeld}
	case cur.agent == "" && len(answers) > 1:
		return &AskError{severalUnread}
	}
	shapes := make([]AskShape, len(answers))
	for i, a := range answers {
		shapes[i] = AskShape{Options: a.Choices, Multi: a.Multi}
		if len(a.Choices) == 0 {
			// An answer without the record's list.
			shapes[i].Options = a.Labels
		}
		if i == 0 && len(a.Choices) == 0 {
			shapes[i].Options = nil
			for _, o := range cur.Options {
				if !o.Text {
					shapes[i].Options = append(shapes[i].Options, o.Label)
				}
			}
		}
	}
	words, all := AtTerminal(cur.agent, shapes)
	for i, a := range answers {
		switch {
		case a.Text != "" && (words[i] != "" || cur.agent == "" || a.Text == copilotOther):
			return &AskError{textNotRecorded}
		case a.Text != "" && cells(a.Text) > cur.room():
			return &AskError{fieldLong}
		case a.Multi && cur.agent == "":
			return &AskError{severalByKeys}
		case len(a.Labels) == 0 && a.Text == "":
			return &AskError{"Answer every question"}
		}
	}
	switch {
	case all != "":
		return &AskError{all}
	case cur.agent != "" && !cur.formOf(answers):
		return &AskError{otherDialog}
	}
	return nil
}

// room is how many cells of words a field of the dialog shows on its row.
func (d dialog) room() int {
	if d.field != nil {
		return d.field.room
	}
	return d.width - 4
}

// press looks at the screen and sends keys only while the dialog there is
// what expect holds for, else it stops with why.
func (d choiceDriver) press(expect func(dialog, string) bool, why string, literal bool, keys ...string) error {
	if panelock.Stopped(d.ctx, d.id, d.gen) {
		return &AskError{"A stop was sent to the terminal; nothing more was typed"}
	}
	screen, err := d.s.cfg.Tmux.CapturePane(d.ctx, d.target)
	if err != nil {
		d.lostRead()
		return &AskError{"The terminal could not be read; nothing more was typed"}
	}
	c, ok := readDialog(screen)
	if !ok || !dialogShown(d.ctx, screen) {
		return &AskError{otherDialog}
	}
	if !expect(c, screen) {
		return &AskError{why}
	}
	return d.keys(literal, keys...)
}

// at is the check that the dialog is still cur, its cursor where it was.
func (d dialog) at(cur dialog) bool { return d.same(cur) && d.Cursor == cur.Cursor }

// clean is at for a key that is no word: the dialog holds no words of the
// desk's, and takes none, so a digit is not typed into them.
func clean(cur dialog) func(dialog, string) bool {
	return func(c dialog, _ string) bool { return c.at(cur) && !c.draft }
}

// typeWords types text into cur's text field and presses Enter: only once
// the cursor is on the field's row and the field shows empty do the words
// go, and only once it shows them, every one and no other, does Enter. A
// field that holds something is left as it is, whoever typed it.
func (d choiceDriver) typeWords(cur dialog, text string) error {
	cur, err := d.moveTo(cur, cur.TextRow)
	if err != nil {
		return err
	}
	open, ok := d.await(func(c dialog) bool { return c.at(cur) && c.field != nil })
	if !ok {
		return &AskError{fieldShut}
	}
	holds := func(words string) func(dialog, string) bool {
		return func(c dialog, _ string) bool { return c.at(open) && c.field != nil && c.field.holds == words }
	}
	if open.field.holds != "" {
		return &AskError{fieldHeld}
	}
	if cells(text) > open.field.room {
		return &AskError{fieldLong}
	}
	if err := d.press(holds(""), fieldShut, true, text); err != nil {
		return err
	}
	if _, ok := d.await(func(c dialog) bool { return holds(text)(c, "") }); !ok {
		return &AskError{fieldOther}
	}
	if err := d.press(holds(text), fieldOther, false, "Enter"); err != nil {
		return err
	}
	return d.left(open)
}

// tick picks a's choices in a pick-any list, one key a time, and leaves the
// question only while the list shows them, all of them and no other, as
// ticked. A tick that changes at the desk meanwhile stops it.
func (d choiceDriver) tick(cur dialog, a AskAnswer) error {
	rows, err := choiceRows(cur.Choice, a)
	if err != nil {
		return err
	}
	if len(rows) == 0 {
		return &AskError{"Pick an answer"}
	}
	for i, o := range cur.Options {
		if o.Text && o.Checked {
			return &AskError{fieldHeld}
		}
		if cur.Digits && !o.Text && i > 8 {
			return &AskError{noDigit}
		}
	}
	for i := range cur.Options {
		if cur.Options[i].Text || slices.Contains(rows, i) == cur.Options[i].Checked {
			continue
		}
		key := "Space"
		if cur.Digits {
			key = digit(i)
		} else if cur, err = d.moveTo(cur, i); err != nil {
			return err
		}
		if err := d.press(clean(cur), tickOther, false, key); err != nil {
			return err
		}
		want := cur
		want.Options = slices.Clone(cur.Options)
		want.Options[i].Checked = !want.Options[i].Checked
		next, ok := d.await(func(c dialog) bool { return c.same(want) })
		if !ok {
			return &AskError{tickOther}
		}
		cur = next
	}
	for i, o := range cur.Options {
		if !o.Text && o.Checked != slices.Contains(rows, i) {
			return &AskError{tickOther}
		}
	}
	key := cur.Next
	switch {
	case cur.agent == "crush":
		key = "]" // "] next tab": what Enter does on a row is not shown
	case key == "":
		key = "Enter"
	}
	if err := d.press(clean(cur), tickOther, false, key); err != nil {
		return err
	}
	return d.left(cur)
}

var (
	kimiAsked    = regexp.MustCompile(`^\s+Q\s+(\S.*)$`)
	kimiAnswered = regexp.MustCompile(`^\s+→\s+(\S.*)$`)
	kimiSubmit   = regexp.MustCompile(`^\s*→ \[1\] Submit$`)
	ompAnswered  = regexp.MustCompile(`^\s*\d{1,2}\.\s+(\S.*)$`)
	crushPicked  = regexp.MustCompile(`^\s*• (\S.*)$`)
)

// reviewShows reports whether agent's page before sending lists answers,
// each with its picks in the order of the list, and nothing besides:
// kimi/real-ask-review.txt, omp/real-ask-review.txt and
// crush/real-ask-confirm.txt in detect/testdata.
func reviewShows(agent, screen string, answers []AskAnswer) bool {
	var got []string // one for each question, name and picks
	var lines []string
	switch agent {
	case "kimi":
		lines = after(screen, "Review your answer before submit")
	case "omp":
		lines = after(screen, "Review answers")
	case "crush":
		all, ok := crushPane(strings.Split(screen, "\n"))
		if !ok {
			return false
		}
		for i, l := range all {
			if crushAsk.MatchString(l) {
				lines = all[i+1:]
			}
		}
	}
	open, sent := false, agent != "kimi"
	for _, l := range lines {
		if u, ok := unboxed(l); ok {
			l = u
		}
		l = strings.TrimRight(l, " ")
		sent = sent || kimiSubmit.MatchString(l)
		var m []string
		switch {
		case agent == "kimi" && strings.HasPrefix(strings.TrimSpace(l), "Ready to submit"):
			open = false
		case agent == "kimi" && open && kimiAnswered.MatchString(l) && len(got) > 0:
			got[len(got)-1] += ": " + kimiAnswered.FindStringSubmatch(l)[1]
			continue
		case agent == "kimi" && len(got) <= len(answers):
			m = kimiAsked.FindStringSubmatch(l)
		case agent == "omp":
			m = ompAnswered.FindStringSubmatch(l)
		case agent == "crush":
			m = crushPicked.FindStringSubmatch(l)
		}
		switch {
		case m != nil:
			got, open = append(got, m[1]), true
		case strings.TrimSpace(l) == "":
			open = false
		case open:
			got[len(got)-1] += " " + strings.TrimSpace(l) // folded
		}
	}
	if !sent || len(got) != len(answers) {
		return false
	}
	// OMP's suggestion marker belongs to the selection list. ParseChoice
	// already removes it there. On a review page those words are literal.
	for i, a := range answers {
		picks := ": " + strings.Join(inOrder(a), ", ")
		if g := normalise(got[i]); g != normalise(a.Prompt+picks) && (agent == "kimi" || a.Above == "" || g != normalise(a.Above+picks)) {
			return false
		}
	}
	return true
}

// after is the lines of screen below the last one that reads words.
func after(screen, words string) []string {
	lines := strings.Split(screen, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		l := lines[i]
		if u, ok := unboxed(l); ok {
			l = u
		}
		if strings.TrimSpace(l) == words {
			return lines[i+1:]
		}
	}
	return nil
}

// inOrder is a's picks in the order of its list, as the dialogs name them.
func inOrder(a AskAnswer) []string {
	if len(a.Picks) != len(a.Labels) || len(a.Choices) == 0 {
		at := func(l string) int {
			return slices.IndexFunc(a.Choices, func(c string) bool { return normalise(c) == normalise(l) })
		}
		out := slices.Clone(a.Labels)
		slices.SortStableFunc(out, func(x, y string) int { return at(x) - at(y) })
		return out
	}
	places := slices.Clone(a.Picks)
	slices.Sort(places)
	out := make([]string, 0, len(places))
	for _, p := range places {
		if p < 1 || p > len(a.Choices) {
			return a.Labels
		}
		out = append(out, a.Choices[p-1])
	}
	return out
}
