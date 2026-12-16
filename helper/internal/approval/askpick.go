package approval

import (
	"strings"

	"github.com/gettogo/togo/helper/internal/detect"
)

// A question's choices are found on screen by their words, and two can
// read the same. An answer then also says which it took, by its place
// among the question's choices (AskAnswer.Picks), and the row at that
// place is taken. When it does not say, nothing is typed: the words alone
// would type the first.

// twoAlike is why an answer is not typed when it does not say which of
// two choices with the same words it took.
const twoAlike = "Two choices read the same; answer it in the terminal"

// pickRow finds the row of a's k-th label among a dialog's rows in order:
// labels, with text rows marked. fold compares without case. A label no
// row has, or a row it cannot tell, is an AskError.
func pickRow(labels []string, text []bool, fold bool, a AskAnswer, k int) (int, error) {
	same := func(x, y string) bool {
		if fold {
			return strings.EqualFold(normalise(x), normalise(y))
		}
		return normalise(x) == normalise(y)
	}
	label := a.Labels[k]
	var rows []int
	var choices []int // the rows of the question's choices, in order
	for i, l := range labels {
		if text != nil && text[i] {
			continue
		}
		choices = append(choices, i)
		if same(l, label) {
			rows = append(rows, i)
		}
	}
	switch {
	case len(rows) == 0:
		return -1, &AskError{"The terminal does not offer " + label}
	case len(rows) == 1:
		return rows[0], nil
	}
	if k < len(a.Picks) && a.Picks[k] > 0 && a.Picks[k] <= len(choices) {
		for _, r := range rows {
			if r == choices[a.Picks[k]-1] {
				return r, nil
			}
		}
	}
	return -1, &AskError{twoAlike}
}

// askRows finds the rows of every label of a in Claude Code's dialog.
func askRows(cur detect.Ask, a AskAnswer) ([]int, error) {
	labels := make([]string, len(cur.Options))
	for i, o := range cur.Options {
		labels[i] = o.Label
	}
	return rowsOf(labels, nil, false, a)
}

// choiceRows finds them in a selection list.
func choiceRows(cur detect.Choice, a AskAnswer) ([]int, error) {
	labels, text := make([]string, len(cur.Options)), make([]bool, len(cur.Options))
	for i, o := range cur.Options {
		labels[i], text[i] = o.Label, o.Text
	}
	return rowsOf(labels, text, true, a)
}

// formRows finds them in a form's group.
func formRows(f detect.Form, a AskAnswer) ([]int, error) {
	labels, text := make([]string, len(f.Options)), make([]bool, len(f.Options))
	for i, o := range f.Options {
		labels[i], text[i] = o.Label, o.Text
	}
	return rowsOf(labels, text, false, a)
}

func rowsOf(labels []string, text []bool, fold bool, a AskAnswer) ([]int, error) {
	rows := make([]int, len(a.Labels))
	for k := range a.Labels {
		r, err := pickRow(labels, text, fold, a, k)
		if err != nil {
			return nil, err
		}
		rows[k] = r
	}
	return rows, nil
}
