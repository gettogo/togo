package detect

import (
	"slices"
	"strings"
)

// A form of OMP's holds one or more questions, one of them open and the
// others folded (ompform.go, testdata/omp/real-form-*.txt). From the top
// it is the questions in the order of the record, each a block between
// blank lines, and Submit. Text above the first question is always drawn;
// text above a later one, or below the last, only while that question is
// open (testdata/omp/v19/fields-*.txt, tail-*.txt).

// OMPField is one question of a form's record, as an answer leaves it.
type OMPField struct {
	// Above is what the record says above the question, "" for nothing.
	Above  string
	Prompt string
	// Labels are its choices in order; a text field has none.
	Labels []string
	Multi  bool
	// Dropdown says it is one, not a group of rows.
	Dropdown bool
	// Other says omp adds a row for other words to the choices.
	Other bool
	// Picks are the indexes of the choices the answer checks. Kept says
	// the answer leaves the question as the form holds it instead.
	Picks []int
	Kept  bool
}

// OMPFields is a form's whole record.
type OMPFields []OMPField

// Shown reports whether f holds o's questions in their order and nothing
// besides, whatever is picked in them so far.
func (o OMPFields) Shown(f Form) bool { return o.holds(f, false) }

// Answered reports whether f stands on Submit with o's questions and
// nothing besides, and each question the answer gives shows its picks, all
// of them and no other. Only then does Enter give that answer.
func (o OMPFields) Answered(f Form) bool {
	return f.Stop == FormSubmit && f.Fix == 0 && f.Error == "" && o.holds(f, true)
}

func (o OMPFields) holds(f Form, picked bool) bool {
	if f.Scrolled || len(o) == 0 {
		return false // a part of it is not on the screen
	}
	open := -1
	if f.Stop != FormSubmit {
		if open = slices.IndexFunc(o, func(q OMPField) bool { return normalise(q.Prompt) == normalise(f.Prompt) }); open < 0 {
			return false
		}
	}
	blocks := formBlocks(f.Lines)
	for i, q := range o {
		if i == 0 || i == open {
			n, ok := textBlocks(blocks, q.Above)
			if !ok {
				return false
			}
			blocks = blocks[n:]
		}
		if len(blocks) == 0 || i == open && !q.opened(f, blocks[0]) || i != open && !q.closed(blocks[0], f.Width, picked) {
			return false
		}
		blocks = blocks[1:]
	}
	return len(blocks) == 1 && len(blocks[0]) == 1 && formSubmit.MatchString(blocks[0][0])
}

// textBlocks is how many of the first blocks say text, word for word.
func textBlocks(blocks [][]string, text string) (int, bool) {
	want, got := normalise(text), ""
	for n := 0; ; n++ {
		if got == want {
			return n, true
		}
		if n == len(blocks) || !strings.HasPrefix(want, got) {
			return 0, false
		}
		got = normalise(got + " " + strings.Join(blocks[n], " "))
	}
}

// opened reports whether block is q, the question f has open: its rows and
// nothing else, with every choice of the record in its place. A dropdown
// shows one choice at a time, its place and how many there are.
func (q OMPField) opened(f Form, block []string) bool {
	if !slices.ContainsFunc(block, func(l string) bool { return formCursor.MatchString(l) }) {
		return false // the open one is elsewhere: two read the same
	}
	row := func(l string) bool { return strings.HasPrefix(strings.TrimLeft(l, " "), "│") }
	if f.Stop == FormOption || f.Stop == FormOther {
		row = formOption.MatchString
	}
	first := slices.IndexFunc(block, row)
	if first < 0 || slices.ContainsFunc(block[first:], func(l string) bool { return !row(l) && !formWrapped(l) }) {
		return false
	}
	switch f.Stop {
	case FormOption, FormOther:
		// Rows below one that reads like Other are not among the options.
		rows := 0
		for _, l := range block[first:] {
			if row(l) {
				rows++
			}
		}
		return !q.Dropdown && rows == len(f.Options) && f.Multi == q.Multi && sameLabels(f.Options, q.Labels) && q.otherRow(f.Options)
	case FormSelect:
		return q.Dropdown && !q.Multi && !q.Other && f.Of == len(q.Labels) && f.At >= 1 && f.At <= f.Of && normalise(q.Labels[f.At-1]) == normalise(f.Value)
	}
	return f.Stop == FormText && len(q.Labels) == 0
}

// otherRow reports whether options end in the row for other words when q
// has one, and hold none otherwise.
func (q OMPField) otherRow(options []ChoiceOption) bool {
	at := slices.IndexFunc(options, func(o ChoiceOption) bool { return o.Text })
	if !q.Other {
		return at < 0
	}
	return at >= 0 && at == len(options)-1
}

// closed reports whether block is q folded: a mark, the question whole and
// one line of what it holds, for a list its very choices. With picked, it
// must show exactly q's picks, unless q is kept.
func (q OMPField) closed(block []string, width int, picked bool) bool {
	mark, _, _ := strings.Cut(block[0], " ")
	last := len(block) - 1
	if mark == "!" && !picked {
		last-- // what is wrong with it, under what it holds
	}
	if last < 1 || mark != "✓" && mark != "○" && (mark != "!" || picked) || !foldedPrompt(block[:last], q.Prompt) {
		return false
	}
	line := strings.TrimRight(block[last], " ")
	if len(q.Labels) == 0 {
		return len(line) > 2 && line[:2] == "  " && line[2] != ' '
	}
	if picked && !q.Kept {
		want, told := q.folded(width)
		return told && mark == "✓" && line == want
	}
	return line == foldedLine(q.Labels, checkedIn(line, q.Labels), width)
}

// checkedIn reads which of labels line marks, going by their places. The
// line is these choices' only when it is drawn again from the answer.
func checkedIn(line string, labels []string) []bool {
	on, r, at := make([]bool, len(labels)), []rune(line), 3
	for i, l := range labels {
		if at < len(r) && r[at] == '✓' {
			on[i] = true
			at += 2
		}
		at += len([]rune(cutAt(normalise(l), 20))) + 3
	}
	return on
}

// Told reports whether what q holds can be told from anything else once it
// is folded in a form of width cells.
func (q OMPField) Told(width int) bool {
	if !q.Kept {
		_, told := q.folded(width)
		return told
	}
	// Left alone, it is not drawn whole when the line is cut: more could be
	// checked past the edge.
	line := foldedLine(q.Labels, make([]bool, len(q.Labels)), 1<<20)
	return len(q.Labels) == 0 || oneCell(q.Labels) && len([]rune(line))+2*len(q.Labels) <= width
}

// folded is q's line with its picks, and whether it can be told from any
// other. Boxes may have words in Other checked beside them, drawn after
// the last choice (v19/wide-other-submit.txt); a line cut at the edge hides
// them (v19/narrow-other-submit.txt). A list drops such words for its pick.
func (q OMPField) folded(width int) (string, bool) {
	want, told := foldedPicks(q.Labels, q.Picks, q.Multi, width)
	return want, told && !(q.Multi && q.Other && strings.HasSuffix(want, "…") && len([]rune(want)) == width)
}

// foldedPrompt reports whether lines, a mark before the first and two
// spaces before the others, are prompt, every word.
func foldedPrompt(lines []string, prompt string) bool {
	words := make([]string, len(lines))
	for i, l := range lines {
		r := []rune(l)
		if len(r) < 3 || r[1] != ' ' || r[2] == ' ' || i > 0 && r[0] != ' ' {
			return false
		}
		words[i] = string(r[2:])
	}
	return len(lines) > 0 && normalise(strings.Join(words, " ")) == normalise(prompt)
}

// foldedPicks is the line of choices with picks checked, and whether it
// can be told from the line with any other choices checked, or none.
//
// The line holds every choice, each cut at 20 cells and the line at the
// box's edge (v19/ask-pills-submit.txt). Each pick's 20 cells must be on
// it. What a longer pick says after them is not on the screen: that it is
// the record's was seen while the question was open, whole and ticked,
// right before the key that left it. A form whose pick is replaced after
// that by one with the same first 19 letters, under an unchanged record,
// cannot be told from this one here. No reading of the fold could.
func foldedPicks(labels []string, picks []int, multi bool, width int) (string, bool) {
	if len(picks) == 0 || !multi && len(picks) != 1 {
		return "", false
	}
	on := make([]bool, len(labels))
	for _, p := range picks {
		if p < 0 || p >= len(labels) || on[p] {
			return "", false
		}
		on[p] = true
	}
	if !oneCell(labels) {
		return "", false // where it is cut is not known
	}
	want := foldedLine(labels, on, width)
	end := 0 // the cell after a label
	for i, l := range labels {
		end += 3 + len([]rune(cutAt(normalise(l), 20)))
		if on[i] {
			end += 2
		}
		cut := strings.HasSuffix(want, "…") && len([]rune(want)) == width
		if on[i] && (end > width || cut && end == width) {
			return "", false
		}
	}
	if !multi && foldedLine(labels, make([]bool, len(labels)), width) == want {
		return "", false
	}
	for i := range labels {
		if !multi && on[i] {
			continue
		}
		other := make([]bool, len(labels))
		if multi {
			copy(other, on) // boxes differ one by one, a list by its one pick
		}
		other[i] = !on[i]
		if foldedLine(labels, other, width) == want {
			return "", false
		}
		// Two choices cut to the same words: the check says it is one of them.
		for _, p := range picks {
			if !on[i] && cutAt(normalise(labels[i]), 20) == cutAt(normalise(labels[p]), 20) {
				return "", false
			}
		}
	}
	return want, true
}

// oneCell reports whether every letter of labels is one cell wide for
// certain.
func oneCell(labels []string) bool {
	for _, l := range labels {
		for _, r := range l {
			if r >= 0x300 && (r < 0x370 || r > 0x58f) && (r < 0x2010 || r > 0x2027) {
				return false
			}
		}
	}
	return true
}

func foldedLine(labels []string, on []bool, width int) string {
	pills := make([]string, len(labels))
	for i, l := range labels {
		pills[i] = cutAt(normalise(l), 20)
		if on[i] {
			pills[i] = "✓ " + pills[i]
		}
	}
	return cutAt("   "+strings.Join(pills, "   "), width)
}

// cutAt is s in n cells, its last an ellipsis when it had more.
func cutAt(s string, n int) string {
	r := []rune(s)
	if len(r) <= n || n < 1 {
		return s
	}
	return string(r[:n-1]) + "…"
}
