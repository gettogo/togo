package store

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"slices"
	"strings"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/wire/workspace"
)

// Freeze before hashing. Only the winner of admission receives this copy.
func (a Answer) frozen() Answer {
	fields := slices.Clone(*a.Answers)
	for i := range fields {
		fields[i].OptionIDs = slices.Clone(fields[i].OptionIDs)
	}
	a.Answers = &fields
	return a
}

func (u RequestUpdate) checkForm() error {
	if u.Answers != nil && (u.State != "answered" || u.ChoiceID != "" ||
		u.Decision != "" && u.Decision != "answered" || *u.Answers == nil || !workspace.ValidAnswers(*u.Answers)) {
		return invalid("only a form closure can report field answers")
	}
	if u.Form == nil {
		return nil
	}
	if !u.Form.Valid() || u.Action.Kind != "question" || u.Action.Command != "" ||
		u.ChoiceID != "" || u.Decision != "" && u.Decision != "answered" {
		return invalid("a form needs a complete question definition")
	}
	if u.State == "open" && (len(u.Choices) == 0 || u.ResponseMode == "message" ||
		u.Form.Secret() && u.ResponseMode != "terminal") {
		return invalid("a form needs a display fallback and a safe answer route")
	}
	return nil
}

func (r requestRow) acceptsForm(answers *[]workspace.FieldAnswer) bool {
	var f workspace.Form
	return answers != nil && r.Form != "" && json.Unmarshal([]byte(r.Form), &f) == nil && f.Accepts(*answers)
}

func formHash(answers []workspace.FieldAnswer) string {
	// FieldAnswer contains only strings and lists of strings.
	b, _ := json.Marshal(answers)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// A different salt for each digest keeps equal answers in unrelated rows
// from sharing a fingerprint. Earlier receipts store the plain intent hash.
func saltedDigest(hash string) string {
	salt := rand.Text()
	return salt + "." + digest(salt, hash)
}

func digest(salt, hash string) string {
	sum := sha256.Sum256([]byte(salt + ":" + hash))
	return hex.EncodeToString(sum[:])
}

func matchesDigest(stored, hash string) bool {
	if salt, want, ok := strings.Cut(stored, "."); ok {
		stored, hash = want, digest(salt, hash)
	}
	return subtle.ConstantTimeCompare([]byte(stored), []byte(hash)) == 1
}

// A question item can repeat what the person entered. Keep the closure
// marker in the transcript without modifying the source used for evidence.
func withoutAnswerText(item *harness.Item) *harness.Item {
	if item == nil || item.Question == nil {
		return item
	}
	out, q := *item, *item.Question
	form := workspace.Form{Questions: q.Questions}
	secret := form.Secret()
	if secret {
		disabled := false
		q.Answerable = &disabled
		q.Questions = slices.Clone(q.Questions)
		for i := range q.Questions {
			q.Questions[i].Default = nil
			if q.Questions[i].Secret {
				q.Questions[i].Options = nil
			}
		}
	} else if len(q.Answered) == 0 {
		return item
	}
	q.Answered = make(map[string][]string, len(item.Question.Answered))
	q.AnsweredInWords = nil
	for id := range item.Question.Answered {
		q.Answered[id] = []string{}
	}
	if !secret {
		for _, field := range q.Questions {
			values, answered := item.Question.Answered[field.ID]
			if !answered || slices.Contains(q.AnsweredInWords, field.ID) {
				continue
			}
			picks := []string{}
			words := false
			for _, value := range values {
				if value != "" && slices.ContainsFunc(field.Options, func(o harness.Choice) bool { return o.ID == value }) {
					picks = append(picks, value)
				} else if value != "" {
					words = true
				}
			}
			q.Answered[field.ID] = picks
			if words || slices.Contains(item.Question.AnsweredInWords, field.ID) {
				q.AnsweredInWords = append(q.AnsweredInWords, field.ID)
			}
		}
	}
	out.Question = &q
	return &out
}
