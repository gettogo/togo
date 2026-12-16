package engine

import (
	"testing"

	"github.com/gettogo/togo/helper/internal/harness"
)

// An answer by keys says which choice it took by its place too: two of
// one question can read the same.
func TestKeyedAnswersSayWhichOfTwoAlike(t *testing.T) {
	q := &harness.QuestionBody{Questions: []harness.Question{{ID: "0", Prompt: "Which one?",
		Options: []harness.Choice{{ID: "a", Label: "Yes"}, {ID: "b", Label: "Yes"}, {ID: "c", Label: "No"}}}}}
	keyed, _, _, err := keyedAnswers(q, map[string][]string{"0": {"b"}})
	if err != nil || len(keyed) != 1 || len(keyed[0].Picks) != 1 || keyed[0].Picks[0] != 2 || keyed[0].Labels[0] != "Yes" {
		t.Fatalf("keyed %+v %v", keyed, err)
	}
}
