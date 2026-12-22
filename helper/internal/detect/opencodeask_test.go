package detect

import (
	"os"
	"strings"
	"testing"
)

func formScreen(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile("testdata/opencode/v2/" + name + ".txt")
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

const (
	longQuestion = "Which region should the release run in first, given that both of them are ready and one will be done tomorrow?"
	planQuestion = "Which plan? Both are ready. 1. is quick 2. is slow"
)

// Every state of OpenCode 2.2.5's question dialog is titled with its
// question, and only a single choice whose labels are known in full, with
// nothing typed, takes a digit.
func TestOpenCodeQuestionDialog(t *testing.T) {
	for _, tc := range []struct {
		screen, title, options string
	}{
		{"question-color", "Which color?", "Red|Blue"},
		{"question-region", "Which region?", "North|South"},
		{"question-region-47", "Which region?", "North|South"},
		{"question-region-170", "Which region?", "North|South"},
		{"question-twice-1", "Which color?", "Red|Blue"},
		{"question-twice-2", "Which color?", "Red|Blue"},
		{"question-typing", "Which color?", ""},
		{"question-typed", "Which color?", ""},
		{"question-multi", "Which targets?", ""},
		{"question-tabs", "Which color?", ""},
		{"question-tabs-2", "Which region?", ""},
		{"question-review", formUntitled, ""},
		{"question-long", longQuestion, ""},
		{"question-wrapped", planQuestion, ""},
		{"question-wrapped-47", planQuestion, ""},
		{"question-narrow-44", planQuestion, ""},
	} {
		t.Run(tc.screen, func(t *testing.T) {
			p, ok := Detect(formScreen(t, tc.screen))
			if !ok || p.Form == nil {
				t.Fatalf("not read as the question dialog: %v %+v", ok, p)
			}
			var labels []string
			for _, o := range p.Options {
				labels = append(labels, o.Label)
				if k := p.Keys[o.N]; len(k) != 1 || k[0] != string(rune('0'+o.N)) {
					t.Errorf("option %d is picked with %q", o.N, k)
				}
			}
			if p.Title != tc.title || strings.Join(labels, "|") != tc.options || p.ReadOnly != (tc.options == "") {
				t.Errorf("title %q, options %q, read only %v", p.Title, labels, p.ReadOnly)
			}
		})
	}
}

// The next question, or the same one while words are being typed, is not
// the prompt an earlier answer was meant for.
func TestOpenCodeQuestionsAreToldApart(t *testing.T) {
	color, _ := Detect(formScreen(t, "question-color"))
	for _, next := range []string{"question-region", "question-typing", "question-typed", "question-tabs"} {
		screen := formScreen(t, next)
		if p, ok := Detect(screen); !ok || p.Fingerprint == color.Fingerprint {
			t.Errorf("%s reads as the color question", next)
		}
		if keys, ok := KeysForOption(screen, color.Fingerprint, 1, "Red"); ok {
			t.Errorf("%s takes %q for the color question", next, keys)
		}
	}
}

// With its question cut off by the pane the dialog still holds back
// typing, and names the rows in view.
func TestOpenCodeQuestionCutOff(t *testing.T) {
	_, rows, ok := strings.Cut(formScreen(t, "question-region"), "Which region?\n")
	if !ok {
		t.Fatal("the capture has no region question")
	}
	p, ok := Detect(rows)
	if !ok || p.Form == nil || p.Form.Titled || len(p.Options) != 0 || !p.ReadOnly {
		t.Fatalf("detected %v %+v", ok, p)
	}
	if len(p.Form.Rows) != 2 || p.Form.Rows[0] != (FormRow{1, "North"}) || p.Form.Rows[1] != (FormRow{2, "South"}) {
		t.Fatalf("rows %+v", p.Form.Rows)
	}
}

func TestOpenCodePermissionIsNotAQuestion(t *testing.T) {
	if p, ok := Detect(formScreen(t, "permission")); ok && p.Form != nil {
		t.Fatalf("a permission read as a question: %+v", p)
	}
}
