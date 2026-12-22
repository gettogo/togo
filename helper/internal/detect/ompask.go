package detect

import "strings"

// OMP asks one question in a box titled "Ask": before 19 a list with a
// rule under the question and a key-hint footer (real-ask-single.txt),
// from 19 a form with a Submit row (v19/ask-*.txt). The box can hold more
// than the question: other fields, a tab strip, a paragraph above it. The
// agent's record names only the fields, so a person who saw the record has
// not seen a paragraph.

// OMPAsksOnly reports whether the dialog on screen is OMP's, asks prompt
// with one choice of labels in that order, and holds nothing else. With
// the focus on Submit the form folds its choices, so there only the
// question and that it stands alone are told.
func OMPAsksOnly(screen, prompt string, labels []string) bool {
	if normalise(prompt) == "" || len(labels) < 2 {
		return false
	}
	if c, ok := ParseChoice(screen); ok {
		return !c.Review && !c.Multi && !c.Toggle && !c.Digits && !c.Typing && c.Tabs == 0 && c.Cursor >= 0 &&
			normalise(ompListPrompt(screen)) == normalise(prompt) && sameLabels(c.Options, labels)
	}
	f, ok := ParseForm(screen)
	if !ok || f.Multi || f.Scrolled {
		return false
	}
	blocks := formBlocks(f.Lines)
	if len(blocks) != 2 || len(blocks[1]) != 1 || !formSubmit.MatchString(blocks[1][0]) {
		return false
	}
	switch f.Stop {
	case FormOption, FormOther:
		return normalise(f.Prompt) == normalise(prompt) && sameLabels(f.Options, labels)
	case FormSubmit:
		// "✓ Which color?" over the choices as pills; a long line is cut.
		_, shown, _ := strings.Cut(normalise(strings.Join(blocks[0], " ")), " ")
		want := normalise(prompt)
		if cut := strings.Index(shown, "…"); cut > 0 && cut < len(want) {
			return strings.HasPrefix(want, strings.TrimSpace(shown[:cut]))
		}
		return shown == want || strings.HasPrefix(shown, want+" ")
	}
	return false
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
