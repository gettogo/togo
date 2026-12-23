package workspace

import (
	"encoding/json"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/gettogo/togo/helper/internal/harness"
)

// Form is a single request. A revision covers all its fields in display order.
type Form struct {
	Questions []harness.Question `json:"questions"`
}

// AllowsLegacyPick reports whether an explicit scalar choice answers
// this entire ask. Optionality and a default do not change a chosen ID.
func (f *Form) AllowsLegacyPick() bool {
	if !f.Valid() || len(f.Questions) != 1 {
		return false
	}
	q := f.Questions[0]
	if q.Multi || q.Secret || q.When != nil || len(q.Options) == 0 {
		return false
	}
	for _, o := range q.Options {
		if q.AllowText && o.ID == "text" {
			return false
		}
	}
	return true
}

// OnePick is f, a form of one question, for a route that takes one of the
// choices ids and nothing else: no words, no blank, no other choice.
func (f *Form) OnePick(ids []string) *Form {
	out := &Form{Questions: harness.Clone(f.Questions)}
	for i := range out.Questions {
		q := &out.Questions[i]
		q.AllowText = false
		if q.Required != nil {
			*q.Required = true
		}
		q.Options = slices.DeleteFunc(q.Options, func(o harness.Choice) bool { return !slices.Contains(ids, o.ID) })
		if slices.ContainsFunc(q.Default, func(id string) bool { return !slices.Contains(ids, id) }) {
			q.Default = nil
		}
	}
	return out
}

// FieldAnswer keeps custom text distinct even when it spells an option ID.
type FieldAnswer struct {
	QuestionID string   `json:"questionId"`
	OptionIDs  []string `json:"optionIds,omitempty"`
	Text       string   `json:"text,omitempty"`
}

// Secret applies to the whole submission, including otherwise optional fields.
func (f *Form) Secret() bool {
	if f != nil {
		for _, q := range f.Questions {
			if q.Secret {
				return true
			}
		}
	}
	return false
}

// Valid checks the displayed definition, including references to earlier
// fields. A terminal-only form may contain a field with no available input.
func (f *Form) Valid() bool {
	if f == nil || len(f.Questions) == 0 || len(f.Questions) > harness.MaxQuestions {
		return false
	}
	secret := f.Secret()
	shown := make(map[string]bool, len(f.Questions))
	for _, q := range f.Questions {
		if q.ID == "" || !utf8.ValidString(q.ID) || shown[q.ID] ||
			(q.Secret && len(q.Options) != 0) || (secret && len(q.Default) != 0) {
			return false
		}
		if w := q.When; w != nil {
			if !shown[w.Question] || len(w.Equals) == 0 || !unique(w.Equals) {
				return false
			}
		}
		shown[q.ID] = true
		choices := make(map[string]bool, len(q.Options))
		for _, o := range q.Options {
			if o.ID == "" || !utf8.ValidString(o.ID) || choices[o.ID] || utf8.RuneCountInString(o.Label) > harness.MaxTitle {
				return false
			}
			choices[o.ID] = true
		}
		if !q.Multi && len(q.Default) > 1 || !unique(q.Default) {
			return false
		}
		typed := false
		for _, v := range q.Default {
			if !answerValue(v) {
				return false
			}
			if !choices[v] {
				if !q.AllowText || typed {
					return false
				}
				typed = true
			}
		}
	}
	return true
}

func unique(ids []string) bool {
	seen := make(map[string]bool, len(ids))
	for _, id := range ids {
		if seen[id] {
			return false
		}
		seen[id] = true
	}
	return true
}

func answerValue(v string) bool {
	return len(v) > 0 && len(v) <= 4096 && utf8.ValidString(v) && !strings.ContainsFunc(v, func(r rune) bool {
		return unicode.IsControl(r) && r != '\t' && r != '\n'
	})
}

// ValidAnswers checks the command shape before admission. The RPC decoder
// checks for explicitly empty optional fields. Duplicate question IDs are a
// semantic refusal, unlike duplicate options within a field.
func ValidAnswers(answers []FieldAnswer) bool {
	if len(answers) > harness.MaxQuestions {
		return false
	}
	for _, a := range answers {
		if a.QuestionID == "" || !utf8.ValidString(a.QuestionID) ||
			len(a.OptionIDs) == 0 && a.Text == "" || a.Text != "" && !answerValue(a.Text) ||
			!unique(a.OptionIDs) {
			return false
		}
		for _, id := range a.OptionIDs {
			if !answerValue(id) {
				return false
			}
		}
	}
	return true
}

// Accepts checks one complete answer against the displayed request. Walk
// both lists in order. Skipped fields never supply values, even by default.
func (f *Form) Accepts(answers []FieldAnswer) bool {
	if !f.Valid() || f.Secret() || !ValidAnswers(answers) {
		return false
	}
	given := make(map[string][]string, len(answers))
	for _, q := range f.Questions {
		if !q.Applies(given) {
			continue
		}
		if len(answers) == 0 || answers[0].QuestionID != q.ID {
			if q.Required == nil || *q.Required {
				return false
			}
			continue
		}
		a := answers[0]
		answers = answers[1:]
		if !q.Multi && (len(a.OptionIDs) > 1 || len(a.OptionIDs) > 0 && a.Text != "") {
			return false
		}
		remaining := a.OptionIDs
		for _, option := range q.Options {
			if len(remaining) > 0 && remaining[0] == option.ID {
				remaining = remaining[1:]
			}
		}
		if len(remaining) != 0 {
			return false
		}
		given[q.ID] = a.OptionIDs
		if a.Text != "" {
			if !q.AllowText {
				return false
			}
			given[q.ID] = append([]string{a.Text}, a.OptionIDs...)
		}
	}
	return len(answers) == 0
}

// answerShape checks presence as well as values. The zero values of a
// missing flag and a false flag are identical after ordinary JSON decoding.
func (r Request) answerShape(data []byte) bool {
	var raw struct {
		Form, Choices json.RawMessage
		Action        actionFields
		Outcome       struct{ ChoiceID json.RawMessage }
	}
	if json.Unmarshal(data, &raw) != nil || !r.Action.readable(raw.Action) {
		return false
	}
	if r.Form == nil {
		return raw.Form == nil && len(r.Choices) > 0
	}
	if raw.Choices != nil || r.Action.Kind != "question" || raw.Action.Command != nil ||
		r.ResponseMode == "message" || r.Form.Secret() && r.ResponseMode != "terminal" ||
		r.Outcome != nil && (r.Outcome.Decision != "answered" || raw.Outcome.ChoiceID != nil) ||
		!r.Form.Valid() {
		return false
	}
	var form struct{ Questions []map[string]json.RawMessage }
	if json.Unmarshal(raw.Form, &form) != nil {
		return false
	}
	secret := r.Form.Secret()
	for _, fields := range form.Questions {
		if !questionShape(fields, secret) {
			return false
		}
	}
	return true
}

func questionShape(fields map[string]json.RawMessage, secret bool) bool {
	for _, name := range []string{"id", "prompt", "options", "multi", "allowText"} {
		if fields[name] == nil {
			return false
		}
	}
	for name, raw := range fields {
		if string(raw) == "null" || secret && name == "default" {
			return false
		}
	}
	// Decoding null into a string silently leaves it empty. In a
	// condition that could hide a required field.
	if raw := fields["when"]; raw != nil {
		var when struct{ Equals []*string }
		if json.Unmarshal(raw, &when) != nil || slices.Contains(when.Equals, nil) {
			return false
		}
	}
	var options []map[string]*string
	if json.Unmarshal(fields["options"], &options) != nil {
		return false
	}
	for _, option := range options {
		detail, present := option["detail"]
		if option["id"] == nil || option["label"] == nil || present && detail == nil {
			return false
		}
	}
	return true
}
