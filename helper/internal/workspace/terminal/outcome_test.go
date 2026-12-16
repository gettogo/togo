package terminal

import (
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
)

// A question item's record of its answer closes the request with the
// choice it names and what it decided, and with nothing it does not name.
func TestAQuestionClosureCarriesOnlyWhatItsRecordNames(t *testing.T) {
	one := func(allowText bool) []harness.Question {
		return []harness.Question{{ID: "0", Prompt: "Run it?", AllowText: allowText,
			Options: []harness.Choice{{ID: "once", Label: "Once"}, {ID: "always", Label: "Always"}, {ID: "reject", Label: "Reject"}}}}
	}
	permission := func(answered []string) *harness.QuestionBody {
		return &harness.QuestionBody{Questions: one(false), Answered: map[string][]string{"0": answered}, Approve: "once", Deny: "reject"}
	}
	for _, c := range []struct {
		name             string
		body             *harness.QuestionBody
		decision, choice string
	}{
		{"allowed once", permission([]string{"once"}), "allowed", "once"},
		{"allowed always", permission([]string{"always"}), "allowed", "always"},
		{"denied", permission([]string{"reject"}), "denied", "reject"},
		{"no value", permission([]string{}), "", ""},
		{"two values", permission([]string{"once", "always"}), "", ""},
		{"not offered", permission([]string{"later"}), "", ""},
		{"a question", &harness.QuestionBody{Questions: one(false), Answered: map[string][]string{"0": {"always"}}}, "answered", "always"},
		{"typed", &harness.QuestionBody{Questions: one(true), Answered: map[string][]string{"0": {"only the unit tests"}}}, "answered", textChoice},
		{"several questions", &harness.QuestionBody{Questions: append(one(false), harness.Question{ID: "1", Prompt: "Where?"}),
			Answered: map[string][]string{"0": {"once"}, "1": {"here"}}}, "", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			it := harness.Item{ID: "per_1", TurnID: "t1", Kind: harness.KindQuestion, At: time.Unix(1, 0), Question: c.body}
			r, ok := questionRequest(it, "/home/shop")
			if !ok || len(r.updates) != 2 {
				t.Fatalf("updates %+v", r.updates)
			}
			closed := r.updates[1]
			if closed.State != "answered" || closed.Decision != c.decision || closed.ChoiceID != c.choice {
				t.Fatalf("closed %s, decision %q, choice %q; want %q, %q", closed.State, closed.Decision, closed.ChoiceID, c.decision, c.choice)
			}
		})
	}
}
