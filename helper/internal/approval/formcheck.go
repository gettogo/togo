package approval

import (
	"slices"
	"strings"
	"time"

	"github.com/gettogo/togo/helper/internal/detect"
)

// askRecordWait is how long a submitted form's answer may take to reach
// the agent's own record (the question item closes) before the answer is
// reported as not confirmed. It runs after askWait.
var askRecordWait = 5 * time.Second

// Why a form's answer is not typed, or not submitted.
const (
	formCut   = "The form does not fit on the screen whole; answer it in the terminal"
	formAlike = "On the screen this choice reads like another, or cannot be read for certain; answer it in the terminal"
	notProved = "The terminal does not show this answer, and only this one, on Submit; nothing was submitted. Finish in the terminal"
)

// formFields is what the form must hold for answers, one for each of its
// questions in order: the choices as the person saw them, and each pick's
// place among them.
func formFields(answers []AskAnswer) detect.OMPFields {
	fields := make(detect.OMPFields, len(answers))
	for i, a := range answers {
		q := detect.OMPField{Above: a.Above, Prompt: a.Prompt, Labels: a.Choices, Dropdown: a.Dropdown, Other: a.Other, Multi: a.Multi, Kept: a.Keep}
		for k, l := range a.Labels {
			p := -1 // a label no choice carries: never told
			if k < len(a.Picks) && a.Picks[k] > 0 {
				p = a.Picks[k] - 1
			} else {
				for j, c := range a.Choices {
					if p < 0 && normalise(c) == normalise(l) {
						p = j
					}
				}
			}
			q.Picks = append(q.Picks, p)
		}
		if a.Text != "" && len(a.Choices) == 0 {
			// Words are no pick: what it holds is read by wordsShown.
			q.Picks, q.Kept = nil, true
		}
		fields[i] = q
	}
	return fields
}

// provable says before the first key why the answer could not be proved on
// Submit, or why this is not the form it is for.
func (d formDriver) provable(cur detect.Form, answers []AskAnswer) error {
	switch {
	case cur.Scrolled:
		return &AskError{formCut}
	case !d.fields.Shown(cur):
		return &AskError{otherDialog}
	}
	for i, q := range d.fields {
		if k := slices.Index(q.Picks, -1); k >= 0 {
			return &AskError{"The terminal does not offer " + answers[i].Labels[k]}
		}
		if !q.Told(cur.Width) {
			return &AskError{formAlike}
		}
	}
	if !keptShown(cur, answers) {
		return &AskError{keptHeld}
	}
	for _, a := range answers {
		if a.Text != "" && !fieldReady(cur, a) {
			return &AskError{fieldHeld}
		}
	}
	return nil
}

func otherIndex(f detect.Form) int {
	for i, o := range f.Options {
		if o.Text {
			return i
		}
	}
	return -1
}

// wanted reports the rows of cur's group the answer checks.
func wanted(cur detect.Form, a AskAnswer) []bool {
	want := make([]bool, len(cur.Options))
	if rows, err := formRows(cur, a); err == nil {
		for _, j := range rows {
			want[j] = true
		}
	}
	if o := otherIndex(cur); o >= 0 {
		want[o] = a.Text != ""
	}
	return want
}

// group answers a radio or check-box group.
func (d formDriver) group(cur detect.Form, a AskAnswer) (detect.Form, error) {
	if _, err := formRows(cur, a); err != nil {
		return cur, err
	}
	other := otherIndex(cur)
	if a.Text != "" {
		return cur, &AskError{textNotRecorded}
	}
	if !cur.Multi && len(a.Labels) != 1 {
		return cur, &AskError{"Pick one answer"}
	}
	if cur.Multi && other >= 0 && cur.Options[other].Checked {
		// Words typed into the boxes' Other at the desk count as an answer
		// of their own, and are not ours to take out.
		return cur, &AskError{fieldHeld}
	}
	want := wanted(cur, a)
	var err error
	for i := range cur.Options {
		o := cur.Options[i]
		if o.Text || want[i] == o.Checked || !cur.Multi && !want[i] {
			continue
		}
		if cur, err = d.moveTo(cur, i); err != nil {
			return cur, err
		}
		if err := d.press(at(cur), false, "Space"); err != nil {
			return cur, err
		}
		prompt := cur.Prompt
		next, ok := d.await(func(f detect.Form) bool {
			return f.Prompt == prompt && i < len(f.Options) && f.Options[i].Checked == want[i]
		})
		if !ok {
			return cur, &AskError{"The choice did not stick; finish in the terminal"}
		}
		cur = next
	}
	return d.leaveAnswered(cur, "Tab", a)
}

// wordsShown reports whether form f, on Submit, shows the words of every
// typed answer whole, folded under its question
// (detect/testdata/omp/real-form-submit.txt).
func wordsShown(f detect.Form, answers []AskAnswer) bool {
	for _, a := range answers {
		if a.Text == "" {
			continue
		}
		found := 0
		for _, b := range foldedBlocks(f, a.Prompt) {
			if b.mark == "✓" && b.line == "  "+a.Text {
				found++
			}
		}
		if found != 1 {
			return false
		}
	}
	return true
}

// fieldShows reports that the open field f shows exactly answer a.
func fieldShows(f detect.Form, a AskAnswer) bool {
	switch f.Stop {
	case detect.FormOption, detect.FormOther:
		want := wanted(f, a)
		if _, err := formRows(f, a); err != nil {
			return false
		}
		for i, o := range f.Options {
			if o.Checked != want[i] {
				return false
			}
			if o.Text && want[i] {
				return false // words are not typed into it from away
			}
		}
		return true
	case detect.FormSelect:
		return len(a.Labels) == 1 && a.Text == "" && normalise(f.Value) == normalise(a.Labels[0])
	case detect.FormText:
		t, ok := textOf(a)
		return ok && fieldHolds(f, t)
	}
	return false
}

// keptHeld is why a form is not sent with what the person never saw in it.
const keptHeld = "A question left unanswered holds something else in the terminal; nothing was submitted. Finish in the terminal"

// formAsksWords is the line under a folded text field that is empty
// (omp/real-form-open.txt).
const formAsksWords = "  type your answer"

// folded is a question as the form folds it: its mark, ✓ once it holds an
// answer and ○ before, and the line of what it holds.
type folded struct{ mark, line string }

// foldedBlocks are the folded questions of f that read prompt.
func foldedBlocks(f detect.Form, prompt string) (all []folded) {
	for i := 0; i < len(f.Lines); i++ {
		top := i
		for i < len(f.Lines) && strings.TrimSpace(f.Lines[i]) != "" {
			i++
		}
		if i-top < 2 {
			continue
		}
		mark, asks, _ := strings.Cut(normalise(strings.Join(f.Lines[top:i-1], " ")), " ")
		if (mark == "✓" || mark == "○") && samePromptExact(asks, prompt) {
			all = append(all, folded{mark, strings.TrimRight(f.Lines[i-1], " ")})
		}
	}
	return all
}

// fieldReady reports whether the text field of a typed answer shows empty,
// or the very words, before any key.
func fieldReady(f detect.Form, a AskAnswer) bool {
	if f.Stop != detect.FormSubmit && samePromptExact(f.Prompt, a.Prompt) {
		return fieldHolds(f, "") || fieldHolds(f, a.Text)
	}
	b := foldedBlocks(f, a.Prompt)
	return len(b) == 1 && (b[0] == folded{"○", formAsksWords} || b[0] == folded{"✓", "  " + a.Text})
}

// keptShown reports whether every question the person left unanswered
// shows what its record starts with, or that it holds nothing: they were
// shown no other words or choices, which would go out as theirs.
func keptShown(f detect.Form, answers []AskAnswer) bool {
	return !slices.ContainsFunc(answers, func(a AskAnswer) bool { return a.Keep && !startsAs(f, a) })
}

func startsAs(f detect.Form, a AskAnswer) bool {
	words := strings.Join(a.Default, "")
	on := make([]bool, len(a.Choices))
	for _, l := range a.Default {
		if i := slices.IndexFunc(a.Choices, func(c string) bool { return normalise(c) == normalise(l) }); i >= 0 {
			on[i] = true
		} else if len(a.Choices) > 0 {
			return false
		}
	}
	if f.Stop != detect.FormSubmit && samePromptExact(f.Prompt, a.Prompt) {
		switch f.Stop {
		case detect.FormText:
			return len(a.Choices) == 0 && fieldHolds(f, words)
		case detect.FormSelect:
			return f.At >= 1 && f.At <= len(on) && on[f.At-1]
		}
		for i, o := range f.Options {
			if o.Text && (o.Checked || o.Detail != "") || !o.Text && (i >= len(on) || o.Checked != on[i]) {
				return false
			}
		}
		return true
	}
	b := foldedBlocks(f, a.Prompt)
	if len(b) != 1 {
		return false
	}
	if len(a.Choices) == 0 {
		if words == "" {
			return b[0] == folded{"○", formAsksWords}
		}
		return b[0] == folded{"✓", "  " + words}
	}
	pills := make([]string, len(a.Choices))
	for i, c := range a.Choices {
		r := []rune(normalise(c))
		if len(r) > 20 { // as detect.OMPFields draws them
			r = append(r[:19:19], '…')
		}
		pills[i] = string(r)
		if on[i] {
			pills[i] = "✓ " + pills[i]
		}
	}
	mark := "○"
	if slices.Contains(on, true) {
		mark = "✓"
	}
	return b[0] == folded{mark, "   " + strings.Join(pills, "   ")}
}

// checkForm reads the whole form back before Submit: from its first
// field to Submit, every answered field must show exactly its answer, no
// field may be left out, and omp must show no field to fix. It ends with
// the focus on Submit.
func (d formDriver) checkForm(cur detect.Form, answers []AskAnswer) (detect.Form, error) {
	// To the first field: Shift+Tab until the focus stays.
	for n := 0; n < maxFormMoves; n++ {
		prev := cur
		if err := d.press(at(prev), false, "BTab"); err != nil {
			return cur, err
		}
		next, ok := d.await(func(f detect.Form) bool { return !same(f, prev) })
		if !ok {
			break
		}
		cur = next
	}
	seen := map[int]bool{}
	for n := 0; cur.Stop != detect.FormSubmit; n++ {
		if n >= maxFormMoves {
			return cur, &AskError{"The form could not be read back; finish in the terminal"}
		}
		expect := at(cur)
		for i, a := range answers {
			if !samePromptExact(cur.Prompt, a.Prompt) {
				continue
			}
			if a.Keep {
				was := cur
				expect = func(f detect.Form) bool { return same(f, was) && keptShown(f, answers) }
				if !expect(cur) {
					return cur, &AskError{keptHeld}
				}
				continue
			}
			if !fieldShows(cur, a) {
				return cur, &AskError{"The terminal shows a different answer to " + a.Prompt + "; nothing was submitted. Finish in the terminal"}
			}
			seen[i] = true
			was := cur
			expect = func(f detect.Form) bool { return same(f, was) && fieldShows(f, a) }
		}
		var err error
		if cur, err = d.leaveWith(cur, "Tab", expect); err != nil {
			return cur, err
		}
	}
	for i, a := range answers {
		if !a.Keep && !seen[i] {
			return cur, &AskError{"The form did not show " + a.Prompt + " on the way to Submit; nothing was submitted"}
		}
	}
	for _, l := range cur.Lines {
		if strings.HasPrefix(l, "! ") {
			return cur, &AskError{"omp marks " + strings.TrimSpace(l[2:]) + " to fix; nothing was submitted. Finish in the terminal"}
		}
	}
	if cur.Fix > 0 {
		return cur, &AskError{"omp marks a field to fix; nothing was submitted. Finish in the terminal"}
	}
	return cur, nil
}

// formGone waits for the submitted form to be taken: its frame absent on
// two reads in a row and, with open, the question closed by the agent's
// record of the answer. A frame that stays with a field to fix is omp
// refusing the answers, with its message.
func (d formDriver) formGone(open func() bool) error {
	deadline := time.Now().Add(askWait)
	recorded := deadline.Add(askRecordWait)
	absent, gone := 0, false
	for {
		screen, err := d.s.cfg.Tmux.CapturePane(d.ctx, d.target)
		switch {
		case err != nil:
			d.lostRead()
			absent = 0
		case detect.FormOnScreen(screen):
			absent = 0
			if f, ok := detect.ParseForm(screen); ok && (f.Fix > 0 || f.Error != "") {
				msg := "omp did not take the answers"
				if f.Error != "" {
					msg += ": " + f.Prompt + ": " + f.Error
				}
				return &AskError{msg + ". Finish in the terminal"}
			}
		default:
			absent++
		}
		gone = gone || absent >= 2
		if gone && (open == nil || !open()) {
			return nil
		}
		now := time.Now()
		if !gone && now.After(deadline) {
			return &AskError{"The form is still open; check the terminal"}
		}
		if now.After(recorded) || d.ctx.Err() != nil {
			return &AskError{"The form closed, but omp has not recorded the answer yet; check the terminal"}
		}
		time.Sleep(askPoll)
	}
}
