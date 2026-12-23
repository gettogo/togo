package engine

import (
	"encoding/json"
	"testing"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/spec"
)

// A question goes out with a field for words only where the helper types
// them, and as answered in the terminal where no key gives its answer; the
// question itself keeps its row for words.
func TestQuestionsGoOutWithOnlyTheFieldsThatAreTyped(t *testing.T) {
	list := []harness.Choice{{ID: "Red", Label: "Red"}, {ID: "Blue", Label: "Blue"}}
	yesNo := []harness.Choice{{ID: "Yes", Label: "Yes"}, {ID: "No", Label: "No"}}
	required := true
	one := harness.Question{ID: "a", Prompt: "Which?", Options: list, AllowText: true}
	many := harness.Question{ID: "b", Prompt: "Which ones?", Options: list, AllowText: true, Multi: true}
	words := harness.Question{ID: "c", Prompt: "Name?", AllowText: true}
	form := harness.Question{ID: "d", Prompt: "Name?", AllowText: true, Required: &required}
	formList := harness.Question{ID: "e", Prompt: "Which?", Options: list, AllowText: true, Required: &required}
	filled := form
	filled.Default = []string{"main"}
	alike := harness.Question{ID: "f", Prompt: "Which ones?", AllowText: true, Multi: true,
		Options: []harness.Choice{{ID: "A", Label: "Auth"}, {ID: "B", Label: "Billing"}, {ID: "C", Label: "Auth, Billing"}}}
	for _, c := range []struct {
		name, agent string
		qs          []harness.Question
		field       []bool
		answerable  bool
	}{
		{"copilot, one list", "copilot", []harness.Question{one}, []bool{true}, true},
		{"copilot, a form", "copilot", []harness.Question{one, words, many}, []bool{false, true, false}, true},
		{"copilot, picks before another field", "copilot", []harness.Question{many, words}, []bool{false, true}, false},
		{"copilot, one typed field", "copilot", []harness.Question{words}, []bool{true}, true},
		{"omp form", "omp", []harness.Question{formList, form}, []bool{false, true}, true},
		{"omp list", "omp", []harness.Question{one}, []bool{false}, true},
		{"cline", "cline", []harness.Question{one}, []bool{false}, true},
		{"crush", "crush", []harness.Question{one, many}, []bool{false, false}, true},
		{"crush, pick any alone", "crush", []harness.Question{many}, []bool{false}, false},
		{"crush yes/no", "crush", []harness.Question{{ID: "y", Prompt: "Go?", Options: yesNo}}, []bool{false}, false},
		{"droid", "droid", []harness.Question{one}, []bool{false}, true},
		{"droid, pick any", "droid", []harness.Question{many}, []bool{false}, false},
		{"kimi", "kimi", []harness.Question{many, one}, []bool{false, false}, true},
		{"droid, several", "droid", []harness.Question{one, one}, []bool{false, false}, false},
		{"omp form, a field with a default", "omp", []harness.Question{formList, filled}, []bool{false, false}, false},
		{"kimi, choices alike on its review", "kimi", []harness.Question{alike}, []bool{false}, false},
		{"vibe", "vibe", []harness.Question{one}, []bool{false}, true},
		{"vibe, pick any", "vibe", []harness.Question{many}, []bool{false}, false},
		{"claude's hook", "claude", []harness.Question{one, many}, []bool{true, true}, true},
		{"opencode's server", "opencode", []harness.Question{one, words}, []bool{true, true}, true},
	} {
		s := &sess{ad: &adapter{Adapter: &spec.Adapter{Adapter: c.agent}}}
		it := harness.Item{ID: "q", Kind: harness.KindQuestion, Question: &harness.QuestionBody{Questions: c.qs}}
		body := it.Question
		s.atTerminalLocked(&it)
		raw, err := json.Marshal(it)
		if err != nil {
			t.Fatal(err)
		}
		var out harness.Item
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatal(err)
		}
		if got := out.Question.Answerable == nil || *out.Question.Answerable; got != c.answerable {
			t.Errorf("%s: answerable %v", c.name, got)
		}
		for i, q := range out.Question.Questions {
			if q.AllowText != c.field[i] {
				t.Errorf("%s: question %d takes words: %v", c.name, i+1, q.AllowText)
			}
			if it.Question.Questions[i].AllowText != c.qs[i].AllowText || body.WordsAtTerminal != nil {
				t.Errorf("%s: question %d was changed itself", c.name, i+1)
			}
		}
	}
}
