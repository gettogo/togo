package terminal

import (
	"strings"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/wire/workspace"
)

// QuestionForm produces the same definition before and after a restart. Options without
// entries are encoded as [], while empty defaults disappear. Keep a copy
// so a change at the source cannot change a previously observed request.
func QuestionForm(questions []harness.Question) *workspace.Form {
	f := &workspace.Form{Questions: harness.Clone(questions)}
	secret := f.Secret()
	for i := range f.Questions {
		q := &f.Questions[i]
		if q.Secret || len(q.Options) == 0 {
			q.Options = []harness.Choice{}
		}
		if secret || len(q.Default) == 0 {
			q.Default = nil
		}
	}
	if !f.Valid() {
		return nil
	}
	return f
}

// NeedsForm reports whether a scalar choice would lose part of the ask.
// An option called "text" can collide with a single typed reply.
func NeedsForm(f *workspace.Form) bool {
	if f == nil || len(f.Questions) == 0 {
		return true
	}
	first := f.Questions[0]
	if len(f.Questions) > 1 || first.Multi || first.Secret || first.When != nil ||
		len(first.Default) != 0 || first.Required != nil && !*first.Required {
		return true
	}
	for _, o := range first.Options {
		if first.AllowText && o.ID == textChoice {
			return true
		}
	}
	return false
}

// Preserve the first field for readers that only understand choices.
// A secret field never supplies an option or a place to enter text here.
func displayChoices(first harness.Question) []workspace.Choice {
	if first.Secret {
		return nil
	}
	var choices []workspace.Choice
	reply := first.AllowText
	for _, o := range first.Options {
		label := o.Label
		if strings.TrimSpace(label) == "" {
			label = o.ID
		}
		if strings.TrimSpace(label) == "" {
			return nil
		}
		choices = append(choices, workspace.Choice{ID: o.ID, Label: label, Detail: o.Detail})
		if o.ID == textChoice {
			reply = false
		}
	}
	if reply {
		yes := true
		choices = append(choices, workspace.Choice{ID: textChoice, Label: "Reply", AcceptsText: &yes})
	}
	return choices
}

// observedAnswers reconstructs a submission only from a complete record.
// Missing optional values might mean the agent recorded just part of the
// reply. An empty list, a field with redacted words or an ambiguous
// option is no evidence of what the person sent.
func observedAnswers(f *workspace.Form, q *harness.QuestionBody) *[]workspace.FieldAnswer {
	if f.Secret() || q.JoinedAnswer || len(q.AnsweredInWords) != 0 || len(q.Answered) == 0 {
		return nil
	}
	given := make(map[string][]string)
	var answers []workspace.FieldAnswer
	for _, field := range f.Questions {
		if !field.Applies(given) {
			continue
		}
		values := q.Answered[field.ID]
		if len(values) == 0 {
			return nil
		}
		given[field.ID] = values
		a := workspace.FieldAnswer{QuestionID: field.ID}
		for _, value := range values {
			if value == "" {
				return nil
			}
			pick := false
			for _, o := range field.Options {
				if o.ID == value {
					pick = true
				} else if o.Label == value {
					return nil
				}
			}
			switch {
			case pick && !field.AllowText:
				a.OptionIDs = append(a.OptionIDs, value)
			case !pick && field.AllowText && a.Text == "":
				a.Text = value
			default:
				return nil
			}
		}
		answers = append(answers, a)
	}
	if len(answers) != len(q.Answered) || !f.Accepts(answers) {
		return nil
	}
	return &answers
}
