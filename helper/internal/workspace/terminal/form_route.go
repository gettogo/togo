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
	"github.com/gettogo/togo/helper/internal/workspace/store"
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
		case "opencode", "kilo":
			if i >= engine.MaxSlots || q.ID != strconv.Itoa(i) || omittable {
				return false
			}
		case "opencode2":
			key, ok := replyField(q)
			if !ok || seen[key] {
				return false
			}
			seen[key] = true
		case "omp":
			// Keys pick one choice of the only question. Two choices that
			// read alike cannot be told apart on the screen. OMP adds a row
			// for other words to each group it draws; a question without
			// one can be a dropdown, which shows one choice at a time.
			if !q.AllowText || len(f.Questions) != 1 || !oneList(q) || !eachProvable(adapter, q) {
				return false
			}
		default:
			// Keys pick one choice of the only question here too. What the
			// dialog adds for other words is not offered.
			if !keyedAsks[adapter] || len(f.Questions) != 1 || !oneList(q) || !eachProvable(adapter, q) {
				return false
			}
		}
	}
	return true
}

// oneList reports a question that is one choice of a list whose labels
// differ.
func oneList(q harness.Question) bool {
	return !q.Multi && q.When == nil && len(q.Options) > 1 && !alikeLabels(q.Options)
}

// eachProvable reports whether every choice of q can be told on the
// agent's screen. With one that cannot, its answer would be refused.
func eachProvable(agent string, q harness.Question) bool {
	return !slices.ContainsFunc(q.Options, func(o harness.Choice) bool { return ProvableChoice(agent, q, o.ID) != "" })
}

func alikeLabels(options []harness.Choice) bool {
	seen := make(map[string]bool)
	for _, o := range options {
		words := strings.ToLower(strings.Join(strings.Fields(o.Label), " "))
		if words == "" || seen[words] {
			return true
		}
		seen[words] = true
	}
	return false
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
			if labels[o.Label] || o.Label == "" || strings.TrimSpace(o.Label) != o.Label {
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

// FormReply is one action. Claude joins multiple picks and words with
// commas. Where those parts already contain commas, only the hook can
// confirm the reply. No partial result escapes on refusal.
type FormReply struct {
	Values        map[string][]string
	Refuse        string
	HookProofOnly bool
}

// pickOne is why an answer given with keys that is not one of its choices is not
// typed: words go into no field by keys, and leaving the question out
// would submit whatever the dialog holds.
const pickOne = store.PickOne

// onePicks are the choices of f that can be typed for agent, whose keys
// pick one choice of one question; nil for any other route.
func onePicks(agent string, f *workspace.Form) []string {
	if !KeyedAsk(agent) || !FormAvailable(agent, f) {
		return nil
	}
	var ids []string
	for _, o := range f.Questions[0].Options {
		ids = append(ids, o.ID)
	}
	return ids
}

const PickOption = "That text matches a choice. Select that choice instead."

// FormValues leaves optional and inactive questions out of the reply.
func FormValues(adapter string, f *workspace.Form, answers []workspace.FieldAnswer) FormReply {
	if !FormAvailable(adapter, f) || !f.Accepts(answers) {
		return FormReply{Refuse: "invalid_form"}
	}
	if KeyedAsk(adapter) && (len(answers) != 1 || len(answers[0].OptionIDs) != 1 || answers[0].Text != "") {
		return FormReply{Refuse: pickOne}
	}
	reply := FormReply{Values: make(map[string][]string, len(answers))}
	for _, q := range f.Questions {
		if len(answers) == 0 || answers[0].QuestionID != q.ID {
			continue
		}
		a := answers[0]
		answers = answers[1:]
		values := slices.Clone(a.OptionIDs)
		if a.Text != "" {
			if reason := routeText(adapter, q, a.Text); reason != "" {
				return FormReply{Refuse: reason}
			}
			values = append(values, a.Text)
		}
		if adapter == "claude" && q.Multi {
			if strings.Contains(a.Text, ",") {
				reply.HookProofOnly = true
			}
			for _, o := range q.Options {
				if strings.Contains(o.Label, ",") && slices.Contains(a.OptionIDs, o.ID) {
					reply.HookProofOnly = true
				}
			}
		}
		reply.Values[q.ID] = values
	}
	return reply
}

func routeText(adapter string, q harness.Question, text string) string {
	trimmed := strings.TrimSpace(text)
	if (adapter == "claude" || adapter == "codex") && trimmed == "" {
		return "invalid_form"
	}
	for _, o := range q.Options {
		if adapter == "claude" && trimmed == o.Label {
			return PickOption
		}
		// The action loses the distinction between IDs and custom text.
		if text == o.ID || adapter == "claude" && trimmed == o.ID {
			return "invalid_form"
		}
	}
	if adapter == "opencode2" && strings.HasSuffix(q.ID, "#") && !formNumber(text) {
		return "invalid_form"
	}
	return ""
}
