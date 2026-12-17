package terminal

import (
	"encoding/json"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/engine"
	"github.com/gettogo/togo/helper/internal/wire"
	"github.com/gettogo/togo/helper/internal/wire/workspace"
)

// FormAvailable checks the definition against the agent's reply format.
// The caller also checks Answerable, the live target and the waiting hook.
func FormAvailable(adapter string, f *workspace.Form) bool {
	if !f.Valid() || f.Secret() {
		return false
	}
	seen := make(map[string]bool)
	for i, q := range f.Questions {
		if !q.AllowText && len(q.Options) == 0 || !routeOptions(adapter, q) {
			return false
		}
		// A hook needs every prompt, and a slot left out in the middle
		// becomes an empty answer. Neither can omit an inactive field.
		omittable := q.When != nil || q.Required != nil && !*q.Required
		switch adapter {
		case "claude":
			if i >= wire.MaxQuestions || !q.AllowText || omittable || seen[q.Prompt] ||
				strings.TrimSpace(q.Prompt) == "" || len(q.Prompt) > wire.MaxQuestionPrompt {
				return false
			}
			seen[q.Prompt] = true
		case "codex":
			// requestUserInput asks for one value per question.
			if q.Multi || omittable {
				return false
			}
		case "opencode":
			if i >= engine.MaxSlots || q.ID != strconv.Itoa(i) || omittable {
				return false
			}
		case "opencode2":
			key, ok := replyField(q)
			if !ok || seen[key] {
				return false
			}
			seen[key] = true
		default:
			return false
		}
	}
	return true
}

func routeOptions(adapter string, q harness.Question) bool {
	if len(q.Options) == 0 {
		return true
	}
	labels := make(map[string]bool)
	ids := make([]string, len(q.Options))
	for i, o := range q.Options {
		ids[i] = o.ID
		if (adapter == "claude" || adapter == "codex") && strings.TrimSpace(o.ID) == "" {
			return false
		}
		// Claude receives the labels joined with ", " in one string.
		if adapter == "claude" {
			if labels[o.Label] || o.Label == "" || strings.TrimSpace(o.Label) != o.Label || q.Multi && strings.Contains(o.Label, ", ") {
				return false
			}
			labels[o.Label] = true
		}
	}
	// Every offered ID must fit the wire's answer-value limits.
	return workspace.ValidAnswers([]workspace.FieldAnswer{{QuestionID: q.ID, OptionIDs: ids}})
}

// OpenCode 2's form filter strips the type marker before building one
// object. Different question IDs must never write to the same property.
var replyFieldKey = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,64}$`)

func replyField(q harness.Question) (string, bool) {
	base := q.ID
	switch {
	case strings.HasSuffix(base, "[]"):
		base = strings.TrimSuffix(base, "[]")
		if !q.Multi {
			return "", false
		}
	case q.Multi:
		return "", false
	case strings.HasSuffix(base, "!"):
		base = strings.TrimSuffix(base, "!")
		if q.AllowText || len(q.Options) != 2 {
			return "", false
		}
		for _, o := range q.Options {
			if o.ID != "true" && o.ID != "false" {
				return "", false
			}
		}
	case strings.HasSuffix(base, "#"):
		base = strings.TrimSuffix(base, "#")
		if !q.AllowText || len(q.Options) > 0 || len(q.Default) != 0 && !formNumber(q.Default[0]) {
			return "", false
		}
	}
	return base, replyFieldKey.MatchString(base)
}

// A number passes through ParseFloat and json.Marshal in the form filter.
// Refuse changes in spelling or precision, including a rounded integer.
func formNumber(text string) bool {
	value, err := strconv.ParseFloat(text, 64)
	if err != nil {
		return false
	}
	raw, err := json.Marshal(value)
	return err == nil && string(raw) == text
}

// FormValues builds one answer action. Omitted questions stay absent,
// including an optional field with a default. No partial result escapes.
func FormValues(adapter string, f *workspace.Form, answers []workspace.FieldAnswer) (map[string][]string, bool) {
	if !FormAvailable(adapter, f) || !f.Accepts(answers) {
		return nil, false
	}
	out := make(map[string][]string, len(answers))
	for _, q := range f.Questions {
		if len(answers) == 0 || answers[0].QuestionID != q.ID {
			continue
		}
		a := answers[0]
		answers = answers[1:]
		values := slices.Clone(a.OptionIDs)
		if a.Text != "" {
			if !routeText(adapter, q, a.Text) {
				return nil, false
			}
			values = append(values, a.Text)
		}
		out[q.ID] = values
	}
	return out, true
}

func routeText(adapter string, q harness.Question, text string) bool {
	trimmed := strings.TrimSpace(text)
	if (adapter == "claude" || adapter == "codex") && trimmed == "" {
		return false
	}
	if adapter == "claude" && q.Multi && strings.Contains(text, ", ") {
		return false
	}
	for _, o := range q.Options {
		// The action loses the distinction between IDs and custom text.
		// Claude also turns IDs into labels and trims its recorded result.
		if text == o.ID || adapter == "claude" && (text == o.Label || trimmed == o.ID || trimmed == o.Label) {
			return false
		}
	}
	return adapter != "opencode2" || !strings.HasSuffix(q.ID, "#") || formNumber(text)
}
