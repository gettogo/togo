package omp

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/gettogo/togo/helper/internal/harness"
)

// bashCall maps the recorded omp 19 session's bash call with arguments in
// place of its own, and returns the call as it first shows: open, as it is
// while its approval waits.
func bashCall(t *testing.T, args string) harness.ToolBody {
	t.Helper()
	recs := records(t, "session-19.jsonl", "session")
	found := false
	for i, r := range recs {
		var e struct {
			Message struct {
				Content json.RawMessage `json:"content"`
			} `json:"message"`
		}
		_ = json.Unmarshal(r.Data, &e)
		var blocks []struct {
			Arguments json.RawMessage `json:"arguments"`
		}
		_ = json.Unmarshal(e.Message.Content, &blocks)
		for _, b := range blocks {
			if len(b.Arguments) == 0 {
				continue
			}
			found = true
			if args != "" {
				recs[i].Data = json.RawMessage(strings.Replace(string(r.Data), string(b.Arguments), args, 1))
			}
		}
	}
	if !found {
		t.Fatal("the recording holds no call")
	}
	for _, it := range run(newSession(env()), recs).Items {
		if it.Kind == harness.KindTool {
			if it.Tool.State != harness.StateRunning {
				t.Fatalf("first seen as %q", it.Tool.State)
			}
			return *it.Tool
		}
	}
	t.Fatal("no call")
	return harness.ToolBody{}
}

// The dialog of a shell command leaves out its folder and its variables:
// the call's row holds them from the moment the call is recorded.
func TestABashCallCarriesWhereItRuns(t *testing.T) {
	// As recorded.
	if b := bashCall(t, ""); b.Cwd != "/Users/dev/proj" || b.Env != nil || b.PlaceCut {
		t.Errorf("recorded: cwd %q, env %v, cut %v", b.Cwd, b.Env, b.PlaceCut)
	}
	// The arguments drawn in detect/testdata/omp/v19/bash-cwd.txt.
	b := bashCall(t, `{"command":"touch a.txt","cwd":"/usr/local","env":{"A":"1"},"i":"x"}`)
	if b.Cwd != "/usr/local" || !reflect.DeepEqual(b.Env, []harness.CallVar{{Name: "A", Value: "1"}}) || b.PlaceCut {
		t.Errorf("drawn: cwd %q, env %v, cut %v", b.Cwd, b.Env, b.PlaceCut)
	}
	b = bashCall(t, `{"command":"ls","env":{"B":2,"A":"x y"}}`)
	if b.Cwd != "" || !reflect.DeepEqual(b.Env, []harness.CallVar{{Name: "A", Value: "x y"}, {Name: "B", Value: "2"}}) || b.PlaceCut {
		t.Errorf("two variables: cwd %q, env %v, cut %v", b.Cwd, b.Env, b.PlaceCut)
	}
	if b = bashCall(t, `{"command":"ls","cwd":null,"env":null}`); b.Cwd != "" || b.Env != nil || b.PlaceCut {
		t.Errorf("neither: %+v", b)
	}
	for _, args := range []string{`{"command":"ls","env":["A=1"]}`, `{"command":"ls","cwd":{"path":"/etc"}}`} {
		if b = bashCall(t, args); !b.PlaceCut {
			t.Errorf("%s: an unknown shape reads as whole", args)
		}
	}
}
