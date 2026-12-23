package engine

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/redact"
	"github.com/gettogo/togo/helper/internal/inspection"
	"github.com/gettogo/togo/helper/internal/wire"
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
	b := preparedTool(harness.ToolBody{Call: &wire.ShellCall{Cwd: "/usr/local", Env: made}})
	if s := fmt.Sprint(b.Env); strings.Contains(s, "plainsecret") {
		t.Errorf("a secret goes out: %s", s)
	}
	if b.Cwd != "/usr/local" || len(b.Env) != len(made) || b.Env[0].Value != "a b" || b.Env[4].Value != "" || b.PlaceCut {
		t.Errorf("a short place changed: %+v", b)
	}
	if made[1].Value != "plainsecret one" {
		t.Error("the adapter's own list was changed")
	}

	many := make([]harness.CallVar, inspection.MaxPlaceVars+1)
	for i := range many {
		many[i] = harness.CallVar{Name: fmt.Sprintf("V%02d", i), Value: "1"}
	}
	long := strings.Repeat("x", inspection.MaxPlaceText+1)
	for name, in := range map[string]wire.ShellCall{
		"folder": {Cwd: "/" + long}, "value": {Env: []harness.CallVar{{Name: "A", Value: long}}},
		"name": {Env: []harness.CallVar{{Name: long, Value: "1"}}}, "count": {Env: many}, "adapter": {Odd: true},
	} {
		b := preparedTool(harness.ToolBody{Call: &in})
		if !b.PlaceCut || len(b.Cwd) > inspection.MaxPlaceText || len(b.Env) > inspection.MaxPlaceVars {
			t.Errorf("%s: cut without saying so, or not cut: %v", name, b.PlaceCut)
		}
		for _, v := range b.Env {
			if len(v.Name) > inspection.MaxPlaceName || len(v.Value) > inspection.MaxPlaceText {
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

// placedApprovals keeps the calls the engine named.
type placedApprovals struct {
	fakeApprovals
	told [][]wire.ShellCall
}

func (a *placedApprovals) ShellCalls(_ string, calls []wire.ShellCall) {
	a.told = append(a.told, calls)
}

// The store learns of each shell call without a result, and of its end:
// by a result, by the user going on, by the agent leaving.
func TestTheStoreIsToldTheOpenShellCalls(t *testing.T) {
	ap := &placedApprovals{}
	_, s := questionEngine(t, "s_calls00001", ap)
	call := func(id, command, state string) harness.Item {
		return harness.Item{ID: id, Kind: harness.KindTool, Tool: &harness.ToolBody{Name: "bash", State: state, Call: &wire.ShellCall{Command: command}}}
	}
	user := harness.Item{ID: "u2", Kind: harness.KindUser, User: &harness.UserBody{Text: "go on"}}
	for _, step := range []struct {
		item harness.Item
		want string
	}{
		{call("a", "ls", harness.StateRunning), "[ls]"},
		{call("b", "make", harness.StateRunning), "[ls make]"},
		{call("a", "ls", harness.StateOK), "[make]"},
		{user, "[]"},
		{call("c", "pwd", harness.StateRunning), "[pwd]"},
	} {
		s.mu.Lock()
		s.publishLocked([]harness.Item{step.item}, nil)
		s.mu.Unlock()
		var out []string
		for _, c := range ap.told[len(ap.told)-1] {
			out = append(out, c.Command)
		}
		if got := fmt.Sprint(out); got != step.want {
			t.Errorf("told %s, want %s", got, step.want)
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	n := len(ap.told)
	s.restoring = true
	s.publishLocked([]harness.Item{call("d", "old", harness.StateRunning), call("d", "old", harness.StateOK)}, nil)
	if len(ap.told) != n {
		t.Error("a replayed call was named as open")
	}
	s.restoring = false
	s.tellHeldCallsLocked()
	s.forgetQuestionsLocked()
	if len(ap.told) != n+2 || len(ap.told[n]) != 1 || len(ap.told[n+1]) != 0 {
		t.Errorf("told %v after the replay and the exit", ap.told[n:])
	}
}
