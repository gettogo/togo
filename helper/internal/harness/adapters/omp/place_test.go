package omp

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/wire"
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
// the call holds them from the moment it is recorded.
func TestABashCallCarriesWhereItRuns(t *testing.T) {
	const folder = "/Users/dev/project" // the session's (env)
	for args, want := range map[string]wire.ShellCall{
		"": {Command: "ls", Cwd: "/Users/dev/proj"}, // as recorded
		// The arguments drawn in detect/testdata/omp/v19/bash-cwd.txt.
		`{"command":"touch a.txt","cwd":"/usr/local","env":{"A":"1"},"i":"x"}`: {Command: "touch a.txt", Cwd: "/usr/local", Env: []wire.CallVar{{Name: "A", Value: "1"}}},
		`{"command":"ls","env":{"B":"","A":"x y"}}`:                            {Command: "ls", Env: []wire.CallVar{{Name: "A", Value: "x y"}, {Name: "B"}}},
		`{"command":"ls","cwd":null,"env":null}`:                               {Command: "ls"},
		// A value that is no string is never written as one.
		`{"command":"ls","env":{"N":5,"A":"1"}}`: {Command: "ls", Env: []wire.CallVar{{Name: "A", Value: "1"}}, Odd: true},
		`{"command":"ls","env":{"N":null}}`:      {Command: "ls", Odd: true},
		`{"command":"ls","env":["A=1"]}`:         {Command: "ls", Odd: true},
		// Shapes the schema's own list has, which are not the record's.
		`{"command":"ls","env":[{"name":"A"}]}`:                   {Command: "ls", Odd: true},
		`{"command":"ls","env":[{"name":"A","value":null}]}`:      {Command: "ls", Odd: true},
		`{"command":"ls","env":[{"name":"A","value":"1","x":1}]}`: {Command: "ls", Odd: true},
		`{"command":"ls","env":{"A":{"value":"1"}}}`:              {Command: "ls", Odd: true},
		`{"command":"ls","cwd":{"path":"/etc"}}`:                  {Command: "ls", Odd: true},
		`{"command":["ls"]}`:                                      {Odd: true},
		// The engine takes a secret out before the call is read.
		`{"command":"ls","env":{"API_KEY":null}}`: {Command: "ls", Env: []wire.CallVar{{Name: "API_KEY", Value: "[redacted]"}}},
	} {
		want.Folder = folder
		if b := bashCall(t, args); b.Call == nil || !reflect.DeepEqual(*b.Call, want) {
			t.Errorf("%s: %+v, want %+v", args, b.Call, want)
		}
	}
}

// omp 19.8.4 writes a call before it asks about it, then that it asks, and
// then how that ended. The recording holds four, the last one still asked.
func TestOMPRecordsWhichCallItAsksAbout(t *testing.T) {
	type seen struct{ command, approval, state string }
	var got, want []seen
	for _, it := range run(newSession(env()), records(t, "bash-approval-19.jsonl", "session")).Items {
		if it.Kind == harness.KindTool {
			got = append(got, seen{it.Tool.Call.Command, it.Tool.Call.Approval, it.Tool.State})
		}
	}
	for _, c := range []string{"printf one", "printf two", "printf three", "printf four"} {
		want = append(want, seen{c, "", harness.StateRunning}, seen{c, wire.CallAsked, harness.StateRunning},
			seen{c, wire.CallSettled, harness.StateRunning}, seen{c, wire.CallSettled, harness.StateFailed})
	}
	if want = want[:len(want)-2]; !reflect.DeepEqual(got, want) {
		t.Errorf("read %+v", got)
	}
}
