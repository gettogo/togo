package engine

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/redact"
)

func preparedTool(b harness.ToolBody) harness.ToolBody {
	s := &sess{e: &Engine{red: redact.Redactor{}}, anchors: map[string]*harness.Anchor{"t1": nil}}
	it := harness.Item{ID: "t1", Kind: harness.KindTool, Tool: &b}
	s.prepareLocked(&it, nil)
	s.prepareLocked(&it, nil) // sent again when the call ends
	return *it.Tool
}

// The folder and variables of a call are redacted like the rest of it,
// before they are cut, and a cut is said.
func TestACallsPlaceIsRedactedAndHeldToItsLimits(t *testing.T) {
	t.Parallel()
	made := []harness.CallVar{{Name: "CI", Value: "a b"}, {Name: "OPENAI_API_KEY", Value: "plainsecret one"}, {Name: "npm_config__auth", Value: "plainsecret"},
		{Name: "URL", Value: "https://me:plainsecret@example.com"}, {Name: "EMPTY"}}
	b := preparedTool(harness.ToolBody{Cwd: "/usr/local", Env: made})
	if s := fmt.Sprint(b.Env); strings.Contains(s, "plainsecret") {
		t.Errorf("a secret goes out: %s", s)
	}
	if b.Cwd != "/usr/local" || len(b.Env) != len(made) || b.Env[0].Value != "a b" || b.Env[4].Value != "" || b.PlaceCut {
		t.Errorf("a short place changed: %+v", b)
	}
	if made[1].Value != "plainsecret one" {
		t.Error("the adapter's own list was changed")
	}

	many := make([]harness.CallVar, harness.MaxCallVars+1)
	for i := range many {
		many[i] = harness.CallVar{Name: fmt.Sprintf("V%02d", i), Value: "1"}
	}
	long := strings.Repeat("x", harness.MaxCallPlace+1)
	for name, in := range map[string]harness.ToolBody{
		"folder": {Cwd: "/" + long}, "value": {Env: []harness.CallVar{{Name: "A", Value: long}}},
		"name": {Env: []harness.CallVar{{Name: long, Value: "1"}}}, "count": {Env: many}, "adapter": {PlaceCut: true},
	} {
		b := preparedTool(in)
		if !b.PlaceCut || len(b.Cwd) > harness.MaxCallPlace+3 || len(b.Env) > harness.MaxCallVars {
			t.Errorf("%s: cut without saying so, or not cut: %v", name, b.PlaceCut)
		}
		for _, v := range b.Env {
			if len([]rune(v.Name)) > harness.MaxTitle || len([]rune(v.Value)) > harness.MaxCallPlace {
				t.Errorf("%s: over the limit", name)
			}
		}
	}

	// A call that names neither sends what it did before.
	raw, _ := json.Marshal(preparedTool(harness.ToolBody{Name: "bash"}))
	for _, key := range []string{"cwd", "env", "placeCut"} {
		if strings.Contains(string(raw), `"`+key+`"`) {
			t.Errorf("%s is sent for a call without one", key)
		}
	}
}
