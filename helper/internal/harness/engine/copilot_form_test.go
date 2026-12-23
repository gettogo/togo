package engine

import (
	"context"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/approval"
	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/adapters/copilot"
)

// copilotForm shows the recorded Caching and Platforms fields in that
// order, with the pick-any field last so the keys can be checked.
type copilotForm struct {
	quietTmux
	screens []string
	keys    []string
}

func (f *copilotForm) CapturePane(context.Context, string) (string, error) {
	if len(f.keys) >= len(f.screens) {
		return "", nil
	}
	return f.screens[len(f.keys)], nil
}

func (f *copilotForm) SendKeys(_ context.Context, _ string, _ bool, keys ...string) error {
	f.keys = append(f.keys, keys...)
	return nil
}

func TestCopilotFormFromHookToKeys(t *testing.T) {
	const id = "s_copilotform"
	// The recorded ask_user, reduced to the two choice fields.
	const hook = `{
        "hook_event_name":"PreToolUse", "session_id":"run", "tool_name":"ask_user", "tool_use_id":"ask1",
        "tool_input":{"message":"Please fill in the project details.", "requestedSchema":{"properties":{
            "caching":{"type":"boolean","title":"Caching"},
            "platforms":{"type":"array","title":"Platforms","items":{"type":"string","enum":["iOS","Android","Web"]}}
        }}}
    }`
	factory, ok := harness.LookupMapper(copilot.MapperHooks)
	if !ok {
		t.Fatal("missing Copilot mapper")
	}
	mapper := factory(harness.Env{SessionID: id})
	items, _ := mapper.Map(harness.Record{Source: "hooks", At: time.Now(), Data: []byte(hook)})
	var q *harness.QuestionBody
	for _, it := range items {
		if it.Kind == harness.KindQuestion {
			q = it.Question
		}
	}
	if q == nil {
		t.Fatal("no form in the Copilot hook")
	}
	answers, _, _, err := keyedAnswers(q, map[string][]string{"caching": {"Yes"}, "platforms": {"iOS"}})
	if err != nil {
		t.Fatal(err)
	}
	screen := func(name, old, tabs string) string {
		raw, err := os.ReadFile("../adapters/copilot/testdata/screens/real-ask-batch-" + name + ".txt")
		if err != nil {
			t.Fatal(err)
		}
		return strings.Replace(string(raw), old, tabs, 1)
	}
	caching := screen("boolean", "  Platforms  [Caching]  Project name", " [Caching]  Platforms")
	platforms := screen("multi", " [Platforms]  Caching   Project name", "  Caching  [Platforms]")
	pane := &copilotForm{screens: []string{caching, platforms, strings.Replace(platforms, "• iOS", "✓ iOS", 1)}}
	store := approval.New(approval.Config{Tmux: pane, Pub: quietPub{}})
	if err := store.AnswerChoice(t.Context(), id, answers); err != nil || !slices.Equal(pane.keys, []string{"Enter", "Space", "Enter"}) {
		t.Fatalf("Copilot form sent %q: %v", pane.keys, err)
	}
}
