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
