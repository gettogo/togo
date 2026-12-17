package terminal

import (
	"strings"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/wire/workspace"
)

// Compare the same definition before and after a restart. Options without
// entries are encoded as [], while empty defaults disappear. Keep a copy
// so a change at the source cannot change a previously observed request.
func questionForm(questions []harness.Question) *workspace.Form {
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

// Ordinary scalar choices and the existing single text reply still use
// their own route. An option called "text" can collide with that reply.
func needsForm(f *workspace.Form) bool {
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
		choices = append(choices, workspace.Choice{ID: o.ID, Label: label})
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
