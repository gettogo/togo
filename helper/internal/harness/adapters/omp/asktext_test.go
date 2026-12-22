package omp

import (
	"slices"
	"strings"
	"testing"

	"github.com/gettogo/togo/helper/internal/harness"
)

// ask-text-19.jsonl is five asks of a real omp 19.8.4 session, answered by
// a local stand-in for the model: forms with text around their questions.
// detect/testdata/omp/v19 holds what each drew (fields-, text-, tail- and
// inset-).
func textAsks(t *testing.T) map[string]*harness.QuestionBody {
	t.Helper()
	s := newSession(env())
	out := map[string]*harness.QuestionBody{}
	for _, r := range records(t, "ask-text-19.jsonl", "session") {
		items, _ := s.Map(r)
		for _, it := range items {
			if it.Kind == harness.KindQuestion {
				out[strings.TrimPrefix(it.ID, "ask-call_")] = it.Question
			}
		}
	}
	return out
}

// Text above a question is in its record, as omp draws it.
func TestTextAboveAFormsQuestionIsInItsRecord(t *testing.T) {
	asks := textAsks(t)
	for call, want := range map[string][]string{
		"two": {"The build folder holds 3 GB.",
			"Pick every platform the release is for. The ones left out are built next week, after the signing keys are renewed.", ""},
		"more": {"In a div.\nBare words slanted strong rm -rf link.\n1. One\n2. Two\nBig\nSmall\nLine one\nline two"},
	} {
		q := asks[call]
		if q == nil {
			t.Fatalf("no ask %s", call)
		}
		var got []string
		for _, f := range q.Questions {
			got = append(got, f.Header)
		}
		if !slices.Equal(got, want) || q.Answerable != nil {
			t.Errorf("%s: %q, answerable %v", call, got, q.Answerable)
		}
	}
}

// Text the record has no place for, or cannot hold whole, leaves the form
// at the terminal: the phone would answer without it.
func TestTextTheRecordCannotHoldStaysAtTheTerminal(t *testing.T) {
	asks := textAsks(t)
	for _, call := range []string{"text", "tail", "inset"} { // under the last question, or inside one
		if q := asks[call]; q == nil || q.Answerable == nil || *q.Answerable {
			t.Errorf("%s: offered to the phone", call)
		}
	}
	pick := `<fieldset><legend>Pick</legend><label><input type="radio" name="p" value="a">A</label><label><input type="radio" name="p" value="b">B</label></fieldset>`
	for name, c := range map[string]struct {
		html string
		want bool
	}{
		"no text":           {"<form>\n" + pick + "\n</form>", true},
		"a style":           {`<form><style>p { color: red }</style>` + pick + `</form>`, true},
		"a button":          {`<form>` + pick + `<button type="submit">Send</button></form>`, true},
		"at the limit":      {`<form><p>` + strings.Repeat("x", 4*harness.MaxTitle) + `</p>` + pick + `</form>`, true},
		"over the limit":    {`<form><p>` + strings.Repeat("x", 4*harness.MaxTitle+1) + `</p>` + pick + `</form>`, false},
		"a table":           {`<form><table><tr><td>Costs $5</td></tr></table>` + pick + `</form>`, false},
		"a picture":         {`<form><img src="x" alt="The cost">` + pick + `</form>`, false},
		"a label, no field": {`<form><label>It cannot be undone</label>` + pick + `</form>`, false},
	} {
		qs, _, drivable := formQuestions(c.html)
		if len(qs) != 1 || drivable != c.want {
			t.Errorf("%s: %d questions, drivable %v", name, len(qs), drivable)
		}
		if len(qs) == 1 && len([]rune(qs[0].Header)) > 4*harness.MaxTitle {
			t.Errorf("%s: %d runes", name, len([]rune(qs[0].Header)))
		}
	}
}
