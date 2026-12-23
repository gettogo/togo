package engine

import (
	"slices"

	"github.com/gettogo/togo/helper/internal/approval"
	"github.com/gettogo/togo/helper/internal/harness"
)

// atTerminalLocked marks what of a question answered with keys is answered
// in the terminal only, as the key drivers would refuse it: a phone then
// draws no text field, or no choices to tap, for it. The question keeps
// AllowText, since the dialog on screen is matched by its row for words;
// only the copy that goes out takes none (harness.Question).
func (s *sess) atTerminalLocked(it *harness.Item) {
	if s.ad == nil || len(it.Question.Questions) == 0 {
		return
	}
	shapes := make([]approval.AskShape, len(it.Question.Questions))
	for i, q := range it.Question.Questions {
		shapes[i] = approval.AskShape{Multi: q.Multi, Form: q.Required != nil}
		for _, o := range q.Options {
			shapes[i].Options = append(shapes[i].Options, o.Label)
		}
	}
	words, all := approval.AtTerminal(s.ad.Adapter.Adapter, shapes)
	if all == "" && !slices.ContainsFunc(words, func(w string) bool { return w != "" }) {
		return
	}
	// On a copy: a mapper may keep the body.
	q := *it.Question
	q.Questions = slices.Clone(q.Questions)
	for i := range q.Questions {
		q.Questions[i].WordsAtTerminal = words[i] != ""
	}
	if all != "" {
		no := false
		q.Answerable = &no
	}
	it.Question = &q
}
