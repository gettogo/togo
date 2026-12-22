package detect

import (
	"strings"
	"unicode/utf8"
)

// OMP asks one question in a box titled "Ask": before 19 a list with a
// rule under the question and a key-hint footer (real-ask-single.txt),
// from 19 a form with a Submit row (v19/ask-*.txt). The box can hold more
// than the question: other fields, a tab strip, a paragraph above it. The
// agent's record names only the fields, so a person who saw the record has
// not seen a paragraph.

// OMPAsk is one question of OMP's record and the choice picked for it.
type OMPAsk struct {
	Prompt string
	// Labels are its choices in order, Details what is said under each,
	// "" for none. Pick is the index of the one to answer with.
	Labels, Details []string
	Pick            int
	// Limit is the length, in runes, at which the record cuts a text.
	Limit int
	// Form is set for a question of a form, not of a list.
	Form bool
}

// Provable reports whether a's pick can be told on the screen at all, in a
// box as wide as it needs. When it cannot, no answer is ever typed for it.
func (a OMPAsk) Provable() bool {
	if normalise(a.Prompt) == "" || len(a.Labels) < 2 || a.Pick < 0 || a.Pick >= len(a.Labels) {
		return false
	}
	for _, l := range a.Labels {
		// A text cut in the record is never the one on the screen; a list
		// drops the suffix of a choice, or takes the row for typed words.
		if normalise(l) == "" || cutTo(l, a.Limit) || !a.Form && (recommended.MatchString(l) || textRow.MatchString(l)) {
			return false
		}
	}
	if !a.Form {
		// Its driver reads the last line of the question alone.
		return !strings.Contains(strings.TrimSpace(a.Prompt), "\n")
	}
	_, told := a.folded(1 << 20)
	return told && !cutTo(a.Prompt, a.Limit)
}

// AsksOnly reports whether the dialog on screen is OMP's, asks a with its
// very choices, and holds nothing else. With the focus on Submit, where
// Enter gives the answer, a's pick must also be the one choice checked.
//
// There the form folds: the question whole, and under it one line of the
// choices, each cut at 20 cells and the line at the box's edge
// (v19/ask-pills-submit.txt). A pick that such a line would not tell from
// another choice is refused while the group is still open, before a key.
func (a OMPAsk) AsksOnly(screen string) bool {
	if !a.Provable() {
		return false
	}
	if c, ok := ParseChoice(screen); ok {
		return !a.Form && !c.Review && !c.Multi && !c.Toggle && !c.Digits && !c.Typing && c.Tabs == 0 && c.Cursor >= 0 &&
			normalise(ompListPrompt(screen)) == normalise(a.Prompt) && sameLabels(c.Options, a.Labels) && sameDetails(c.Options, a.Details, a.Limit)
	}
	f, ok := ParseForm(screen)
	if !ok || !a.Form || f.Multi || f.Scrolled || f.Fix != 0 || f.Error != "" {
		return false
	}
	blocks := formBlocks(f.Lines)
	if len(blocks) != 2 || len(blocks[1]) != 1 || !formSubmit.MatchString(blocks[1][0]) {
		return false
	}
	switch f.Stop {
	case FormOption, FormOther:
		for _, l := range blocks[0] {
			if m := formOption.FindStringSubmatch(l); m != nil && !strings.Contains("○◉●", m[2]) {
				return false // another symbol set, whose folded marks no recording shows
			}
		}
		_, told := a.folded(f.Width)
		return told && normalise(f.Prompt) == normalise(a.Prompt) && sameLabels(f.Options, a.Labels)
	case FormSubmit:
		return a.checked(blocks[0], f.Width)
	}
	return false
}

// checked reports whether block is a folded, with its pick checked.
func (a OMPAsk) checked(block []string, width int) bool {
	last := len(block) - 1
	if last < 1 {
		return false
	}
	head := make([]string, last)
	for i, l := range block[:last] {
		mark := "  " // the question's next lines
		if i == 0 {
			mark = "✓ "
		}
		words, ok := strings.CutPrefix(l, mark)
		if !ok || strings.HasPrefix(words, " ") {
			return false
		}
		head[i] = words
	}
	want, told := a.folded(width)
	return told && normalise(strings.Join(head, " ")) == normalise(a.Prompt) && strings.TrimRight(block[last], " ") == want
}

// folded is the line of choices with a's pick checked, and whether it can
// be told from the line with any other choice checked, or none.
func (a OMPAsk) folded(width int) (string, bool) {
	for _, l := range a.Labels {
		for _, r := range l {
			if r >= 0x300 && (r < 0x370 || r > 0x58f) && (r < 0x2010 || r > 0x2027) {
				return "", false // not one cell wide for certain: where it is cut is not known
			}
		}
	}
	want := foldedLine(a.Labels, a.Pick, width)
	for i := -1; i < len(a.Labels); i++ {
		if i != a.Pick && foldedLine(a.Labels, i, width) == want {
			return "", false
		}
	}
	// Two choices cut to the same words: the check says it is one of them.
	for i, l := range a.Labels {
		if i != a.Pick && cutAt(normalise(l), 20) == cutAt(normalise(a.Labels[a.Pick]), 20) {
			return "", false
		}
	}
	return want, true
}

func foldedLine(labels []string, pick, width int) string {
	pills := make([]string, len(labels))
	for i, l := range labels {
		pills[i] = cutAt(normalise(l), 20)
		if i == pick {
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

// ompListPrompt is every line between the list's title and the rule under
// its question.
func ompListPrompt(screen string) string {
	lines := window(screen)
	for i := len(lines) - 1; i >= 0; i-- {
		if !formTitle.MatchString(lines[i]) {
			continue
		}
		var words []string
		for _, l := range lines[i+1:] {
			if strings.HasPrefix(strings.TrimSpace(l), "├") {
				return strings.Join(words, " ")
			}
			inner, ok := boxInner(l)
			if !ok {
				return ""
			}
			words = append(words, inner)
		}
		return ""
	}
	return ""
}

func sameLabels(options []ChoiceOption, labels []string) bool {
	n := 0
	for _, o := range options {
		if o.Text {
			continue
		}
		if n >= len(labels) || normalise(o.Label) != normalise(labels[n]) {
			return false
		}
		n++
	}
	return n == len(labels)
}

// sameDetails compares what is said under each choice, word for word: a
// word the box broke in two is not proved equal. One the record holds cut
// at limit runes is that start of a longer text.
func sameDetails(options []ChoiceOption, details []string, limit int) bool {
	n := 0
	for _, o := range options {
		if o.Text {
			continue
		}
		if n >= len(details) {
			return false
		}
		shown, want := normalise(o.Detail), normalise(details[n])
		if shown != want {
			start := normalise(strings.TrimSuffix(details[n], "…"))
			if !cutTo(details[n], limit) || len(start) < limit/2 || len(shown) <= len(start) || !strings.HasPrefix(shown, start) {
				return false
			}
		}
		n++
	}
	return n == len(details)
}

// cutTo reports a text the record cut at limit runes.
func cutTo(s string, limit int) bool {
	return limit > 0 && utf8.RuneCountInString(s) == limit && strings.HasSuffix(s, "…")
}

// formBlocks splits a form's lines at its blank lines.
func formBlocks(lines []string) [][]string {
	var blocks [][]string
	open := false
	for _, l := range lines {
		if strings.TrimSpace(l) == "" {
			open = false
			continue
		}
		if !open {
			blocks, open = append(blocks, nil), true
		}
		blocks[len(blocks)-1] = append(blocks[len(blocks)-1], l)
	}
	return blocks
}
