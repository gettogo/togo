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

// Every state of OpenCode 2.2.5's question dialog is titled with its
// question and names its choices in full, with nothing to press.
func TestOpenCodeQuestionDialog(t *testing.T) {
	const (
		long  = "Which region should the release run in first, given that both of them are ready and one will be done tomorrow?"
		plan  = "Which plan? Both are ready. 1. is quick 2. is slow"
		reds  = "Red Red side|Blue Blue side"
		lands = "North North side|South South side"
		plans = "Deploy the north region first and then the south region tomorrow morning at nine " +
			"Safer, but it takes a day longer than doing both of the regions at once today|Both"
	)
	for _, tc := range []struct {
		screen, title, rows string
	}{
		{"question-color", "Which color?", reds},
		{"question-region", "Which region?", lands},
		{"question-region-47", "Which region?", lands},
		{"question-region-170", "Which region?", lands},
		{"question-twice-2", "Which color?", reds},
		{"question-typing", "Which color?", reds},
		{"question-typed", "Which color?", reds + "|Gr2✓"},
		{"question-multi", "Which targets?", "iOS iOS side|Mac Mac side"},
		{"question-tabs", "Which color?", reds},
		{"question-tabs-2", "Which region?", lands},
		{"question-review", formUntitled, ""},
		{"question-long", long, "Zone 1 Zone 1 side|Zone 2 Zone 2 side|Zone 3 Zone 3 side|Zone 4 Zone 4 side|Zone 5 Zone 5 side|" +
			"Zone 6 Zone 6 side|Zone 7 Zone 7 side|Zone 8 Zone 8 side|Zone 9 Zone 9 side|Zone 10 Zone 10 side|" +
			"Zone 11 Zone 11 side|Zone 12 Zone 12 side"},
		{"question-wrapped", plan, plans},
		{"question-wrapped-47", plan, plans},
		{"question-narrow-44", plan, plans},
	} {
		t.Run(tc.screen, func(t *testing.T) {
			p, ok := Detect(formScreen(t, tc.screen))
			if !ok || p.Form == nil {
				t.Fatalf("not read as the question dialog: %v %+v", ok, p)
			}
			var rows []string
			for _, r := range p.Form.Rows {
				rows = append(rows, r.Text)
			}
			if p.Title != tc.title || strings.Join(rows, "|") != tc.rows || !p.Form.Whole {
				t.Errorf("title %q, rows %q, whole %v", p.Title, rows, p.Form.Whole)
			}
			if !p.ReadOnly || len(p.Options) != 0 || len(p.Keys) != 0 {
				t.Errorf("offers keys: %+v", p)
			}
		})
	}
}

// The next question, and the same one with any part of a choice changed,
// is another prompt, drawn otherwise. The same dialog at another width, or
// with words being typed in it, is not.
func TestOpenCodeQuestionsAreToldApart(t *testing.T) {
	screen := formScreen(t, "question-region")
	region, _ := Detect(screen)
	for name, next := range map[string]string{
		"question":    formScreen(t, "question-color"),
		"label":       strings.Replace(screen, "2. South", "2. West", 1),
		"description": strings.Replace(screen, "South side", "Delete backups", 1),
	} {
		p, ok := Detect(next)
		if !ok || p.Fingerprint == region.Fingerprint || Drawn(next, p) == Drawn(screen, region) {
			t.Errorf("another %s reads as the same prompt", name)
		}
	}
	for _, same := range [][2]string{{"question-region", "question-region-47"}, {"question-region", "question-region-170"},
		{"question-wrapped", "question-narrow-44"}, {"question-color", "question-typing"}} {
		a, _ := Detect(formScreen(t, same[0]))
		b, _ := Detect(formScreen(t, same[1]))
		if a.Fingerprint != b.Fingerprint || Drawn("", a) != Drawn("", b) {
			t.Errorf("%s reads as another prompt than %s", same[1], same[0])
		}
	}
}

// With its question cut off by the pane the dialog still holds back
// typing, and names the choices in view.
func TestOpenCodeQuestionCutOff(t *testing.T) {
	_, rows, ok := strings.Cut(formScreen(t, "question-region"), "Which region?\n")
	if !ok {
		t.Fatal("the capture has no region question")
	}
	p, ok := Detect(rows)
	if !ok || p.Form == nil || p.Form.Whole || p.Form.Question != "" || len(p.Form.Rows) != 2 || p.Form.Rows[1].Text != "South South side" {
		t.Fatalf("detected %v %+v", ok, p)
	}
}

func TestOpenCodePermissionIsNotAQuestion(t *testing.T) {
	if p, ok := Detect(formScreen(t, "permission")); ok && p.Form != nil {
		t.Fatalf("a permission read as a question: %+v", p)
	}
}
