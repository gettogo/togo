package harness

import (
	"slices"
	"strings"

	"github.com/gettogo/togo/helper/internal/wire"
)

// displayQuestions marks the copy going to a reader of the original
// protocol. Keep the adapter's prompt untouched: the terminal, hook
// reply and question matching can all depend on its exact words.
func (q QuestionBody) displayQuestions() []Question {
	if len(q.WordsAtTerminal) > 0 {
		q.Questions = slices.Clone(q.Questions)
		for i := range q.Questions {
			f := &q.Questions[i]
			f.AllowText = f.AllowText && !slices.Contains(q.WordsAtTerminal, f.ID)
		}
	}
	if q.Inspection == nil || len(q.Questions) == 0 {
		return q.Questions
	}
	prompt := q.Questions[0].Prompt
	if strings.HasPrefix(prompt, wire.InspectionWarning) {
		return q.Questions
	}
	fields := slices.Clone(q.Questions)
	marked := wire.InspectionWarning
	if q.Inspection.Redacted {
		marked = "Some text is hidden. " + marked
	}
	if prompt != "" && !strings.HasPrefix(prompt, marked) {
		marked += "\n" + prompt
	} else if prompt != "" {
		return q.Questions
	}
	r := []rune(marked)
	fields[0].Prompt = string(r[:min(len(r), 4*MaxTitle)])
	return fields
}

// Denies reports whether answers only deny the permission q.
func (q QuestionBody) Denies(answers map[string][]string) bool {
	if q.Deny == "" || len(q.Questions) != 1 || len(answers) != 1 {
		return false
	}
	return slices.Equal(answers[q.Questions[0].ID], []string{q.Deny})
}

// ShowsWhole reports whether the item holds all of what q allows, as the
// agent recorded it.
func (q QuestionBody) ShowsWhole() bool {
	i := q.Inspection
	return i != nil && i.CompleteSource() && !i.Redacted && i.OmittedBytes == 0
}
