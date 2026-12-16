package approval

import (
	"strings"

	"github.com/gettogo/togo/helper/internal/detect"
)

// A question's choices are found on screen by their words, and two can
// read the same. So an answer carries the whole list of choices as the
// person saw it, in its order (AskAnswer.Choices), and each pick's place
// in it (AskAnswer.Picks). The list on screen must be that list, and the
// row at the pick's place must carry its words; a list that differs is a
// changed question, and nothing is typed. A list the screen shows only in
// part cannot prove a place: it differs, and is refused. An answer that
// gives no place types only a choice no other reads like.

// Why an answer is not typed when its choice cannot be told for certain.
const (
	twoAlike       = "Two choices read the same; answer it in the terminal"
	choicesChanged = "The question's choices changed; answer it in the terminal"
)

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
	if len(a.Choices) > 0 {
		// The whole list as the person saw it, in its order.
		if len(a.Choices) != len(choices) {
			return -1, &AskError{choicesChanged}
		}
		for i, c := range choices {
			if !same(labels[c], a.Choices[i]) {
				return -1, &AskError{choicesChanged}
			}
		}
	}
	if k < len(a.Picks) && a.Picks[k] > 0 {
		// Its place and its words, both.
		if p := a.Picks[k]; p <= len(choices) && same(labels[choices[p-1]], label) {
			return choices[p-1], nil
		}
		return -1, &AskError{choicesChanged}
	}
	switch len(rows) {
	case 0:
		return -1, &AskError{"The terminal does not offer " + label}
	case 1:
		return rows[0], nil
	}
	return -1, &AskError{twoAlike}
}

// alikeChoices reports whether two of choices read the same.
func alikeChoices(choices []string) bool {
	seen := map[string]bool{}
	for _, c := range choices {
		if seen[normalise(c)] {
			return true
		}
		seen[normalise(c)] = true
	}
	return false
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
