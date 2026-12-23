package engine

import (
	"strings"
	"testing"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/redact"
)

// Shell items carry the raw command and its output; both go through the
// redactor like tool items do.
func TestShellItemsAreRedacted(t *testing.T) {
	t.Parallel()
	s := &sess{e: &Engine{red: redact.Redactor{}}, anchors: map[string]*harness.Anchor{"sh1": nil}}
	it := harness.Item{ID: "sh1", Kind: harness.KindShell, Shell: &harness.ShellBody{
		Command: "export ANTHROPIC_AUTH_TOKEN=plainsecret1",
		Output:  "OPENAI_API_KEY=plainsecret2\n" + strings.Repeat("x", harness.MaxToolOutput),
	}}
	s.prepareLocked(&it, nil)
	if strings.Contains(it.Shell.Command, "plainsecret") || !strings.Contains(it.Shell.Command, redact.Marker) {
		t.Errorf("command = %q", it.Shell.Command)
	}
	if len(it.Shell.Output) > harness.MaxToolOutput {
		t.Errorf("output not capped: %d", len(it.Shell.Output))
	}
	it2 := harness.Item{ID: "sh1", Kind: harness.KindShell, Shell: &harness.ShellBody{Output: "a\nOPENAI_API_KEY=plainsecret2\nb"}}
	s.prepareLocked(&it2, nil)
	if strings.Contains(it2.Shell.Output, "plainsecret") {
		t.Errorf("output = %q", it2.Shell.Output)
	}
}

// The text a form shows above a question goes out like the question does.
func TestTheTextAboveAQuestionIsRedacted(t *testing.T) {
	t.Parallel()
	s := &sess{e: &Engine{red: redact.Redactor{}}, anchors: map[string]*harness.Anchor{"q1": nil}}
	it := harness.Item{ID: "q1", Kind: harness.KindQuestion, Question: &harness.QuestionBody{Questions: []harness.Question{
		{ID: "a", Header: "OPENAI_API_KEY=plainsecret1 " + strings.Repeat("x", 5*harness.MaxTitle), Prompt: "OPENAI_API_KEY=plainsecret2"}}}}
	s.prepareLocked(&it, nil)
	q := it.Question.Questions[0]
	if strings.Contains(q.Header+q.Prompt, "plainsecret") || len([]rune(q.Header)) > 4*harness.MaxTitle {
		t.Errorf("header %q, prompt %q", q.Header, q.Prompt)
	}
}
