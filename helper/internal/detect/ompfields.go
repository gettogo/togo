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

// opened reports whether block is q, the question f has open.
func (q OMPField) opened(f Form, block []string) bool {
	if !slices.ContainsFunc(block, func(l string) bool { return formCursor.MatchString(l) }) {
		return false // the open one is elsewhere: two read the same
	}
	switch f.Stop {
	case FormOption, FormOther:
		return f.Multi == q.Multi && sameLabels(f.Options, q.Labels)
	case FormSelect:
		return !q.Multi && slices.ContainsFunc(q.Labels, func(l string) bool { return normalise(l) == normalise(f.Value) })
	}
	return f.Stop == FormText && len(q.Labels) == 0
}

// closed reports whether block is q folded: the question whole, then what
// it holds. With picked, it must show exactly q's picks, unless q is kept.
func (q OMPField) closed(block []string, width int, picked bool) bool {
	mark, first := "", []rune(block[0])
	if len(first) > 2 && first[1] == ' ' {
		mark = string(first[:1])
	}
	if picked && !q.Kept {
		want, told := foldedPicks(q.Labels, q.Picks, q.Multi, width)
		last := len(block) - 1
		return told && mark == "✓" && foldedPrompt(block[:last], q.Prompt) && strings.TrimRight(block[last], " ") == want
	}
	if mark != "✓" && mark != "○" && (mark != "!" || picked) {
		return false
	}
	for n := 1; n < len(block); n++ {
		if foldedPrompt(block[:n], q.Prompt) {
			return true
		}
	}
	return false
}

// Told reports whether q's picks can be told from any others once it is
// folded in a form of width cells.
func (q OMPField) Told(width int) bool {
	_, told := foldedPicks(q.Labels, q.Picks, q.Multi, width)
	return q.Kept || told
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
// box's edge (v19/ask-pills-submit.txt).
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
	for _, l := range labels {
		for _, r := range l {
			if r >= 0x300 && (r < 0x370 || r > 0x58f) && (r < 0x2010 || r > 0x2027) {
				return "", false // not one cell wide for certain: where it is cut is not known
			}
		}
	}
	want := foldedLine(labels, on, width)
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
