package dispatch

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness/adapters/hookstyle"
	"github.com/gettogo/togo/helper/internal/harness/e2e/support"
	"github.com/gettogo/togo/helper/internal/harness/enginetest"
	"github.com/gettogo/togo/helper/internal/wire/workspace"
)

// hookedCommand is a command as an agent's hooks and screen were recorded:
// the hooks, by their order in file, up to the one that names it.
type hookedCommand struct {
	agent, file, screen, command, key string
	hooks                             []string
}

var hookedCommands = []hookedCommand{
	{"copilot", "hooks-ask.jsonl", "real-run-command-repo-80x24", "touch x.txt", "1", []string{"sessionStart", "userPromptSubmitted", "preToolUse", "permissionRequest"}},
	{"cursor", "hooks-real-shell.jsonl", "real-run-command-47", "touch x.txt", "y", []string{"sessionStart", "beforeSubmitPrompt", "preToolUse"}},
}

// events are the last recorded payload of each of the hooks before the
// first that holds the command's permission, or its call.
func (h hookedCommand) events(t *testing.T) map[string]json.RawMessage {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "harness", "adapters", h.agent, "testdata", h.file))
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]json.RawMessage{}
	for _, line := range bytes.Split(b, []byte("\n")) {
		var e struct {
			Event   string          `json:"event"`
			Payload json.RawMessage `json:"payload"`
		}
		if json.Unmarshal(line, &e) != nil || !slices.Contains(h.hooks, e.Event) {
			continue
		}
		out[e.Event] = e.Payload
		if e.Event == h.hooks[len(h.hooks)-1] && bytes.Contains(e.Payload, []byte(h.command)) {
			return out
		}
	}
	t.Fatal("the command is not in the recording")
	return nil
}

// From the agent's recorded hooks and screen to the key: the hook names
// the command and the dialog draws it. Without the hook the same dialog is
// left to the terminal.
func TestACommandNamedByItsHookIsAnswered(t *testing.T) {
	for _, h := range hookedCommands {
		for _, named := range []bool{true, false} {
			env := support.NewEnv(t, 10*time.Minute)
			r := newServedRig(t, env, h.agent)
			d, ok := hookstyle.For(h.agent)
			if !ok {
				t.Fatal("no hooks for " + h.agent)
			}
			events := h.events(t)
			for _, name := range h.hooks {
				payload := bytes.ReplaceAll(events[name], []byte("/Users/jamie/proj"), []byte(env.Cwd))
				if !named && bytes.Contains(payload, []byte(`"command"`)) || len(payload) == 0 {
					continue
				}
				f, err := hookstyle.Reduce(d, name, payload, nil)
				if err != nil {
					t.Fatal(err)
				}
				if name == "permissionRequest" {
					r.Term.Open(&enginetest.Dialog{Screen: r.Term.MustCapture("detect/testdata/" + h.agent + "/" + h.screen + ".txt")})
				}
				if err := r.Hook(f); err != nil {
					t.Fatal(err)
				}
				r.WaitHooksIdle(support.Quick)
			}
			r.Term.Open(&enginetest.Dialog{Screen: r.Term.MustCapture("detect/testdata/" + h.agent + "/" + h.screen + ".txt")})
			r.Look()
			q := r.open(t, func(q *workspace.Request, offered bool) bool {
				return strings.HasSuffix(q.Question, h.command) && (q.ResponseMode == "live") == named && offered == named
			})
			if q.Action.Command != h.command || (q.Unanswerable == "") != named {
				t.Fatalf("%s, named %v: %+v", h.agent, named, q)
			}
			got := r.submit(t, "k1", pick(q, "1"))
			keys := r.Term.KeysSent()
			if named && (got.State == "refused" || got.State == "withdrawn" || !slices.Equal(keys, []string{h.key})) || !named && (got.State != "refused" || len(keys) != 0) {
				t.Fatalf("%s, named %v: %+v, keys %q", h.agent, named, got, keys)
			}
		}
	}
}

// Copilot CLI's question the same way: its hook holds the question, the
// dialog draws it, and the keys move to the choice before Enter.
func TestACopilotQuestionIsAnsweredFromItsHook(t *testing.T) {
	h := hookedCommand{agent: "copilot", file: "hooks-ask.jsonl", command: "README title color", hooks: []string{"sessionStart", "userPromptSubmitted", "preToolUse"}}
	env := support.NewEnv(t, 10*time.Minute)
	r := newServedRig(t, env, h.agent)
	d, _ := hookstyle.For(h.agent)
	events := h.events(t)
	for _, name := range h.hooks {
		f, err := hookstyle.Reduce(d, name, bytes.ReplaceAll(events[name], []byte("/Users/jamie/proj"), []byte(env.Cwd)), nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := r.Hook(f); err != nil {
			t.Fatal(err)
		}
		r.WaitHooksIdle(support.Quick)
	}
	screen := func(name string) enginetest.Screen {
		return r.Term.MustCapture("detect/testdata/copilot/" + name + ".txt")
	}
	r.Term.Open(&enginetest.Dialog{Screen: screen("real-ask-single"), Next: map[string]enginetest.Screen{"Down": screen("real-ask-single-moved")}})
	r.Look()
	q := r.open(t, func(q *workspace.Request, offered bool) bool { return q.ResponseMode == "live" && offered })
	if len(q.Choices) != 3 || q.Choices[1].ID != "Green" || q.Choices[1].AcceptsText != nil {
		t.Fatalf("offered %+v", q.Choices)
	}
	got := r.submit(t, "k1", pick(q, "Green"))
	if keys := r.Term.KeysSent(); got.State == "refused" || got.State == "withdrawn" || !slices.Equal(keys, []string{"Down", "Enter"}) {
		t.Fatalf("%+v, keys %q", got, keys)
	}
}

// Copilot CLI's plan, from its recorded hook and dialog: the request says
// only that a plan is ready, so it is the terminal's.
func TestACopilotPlanIsLeftToTheTerminal(t *testing.T) {
	h := hookedCommand{agent: "copilot", file: "hooks-ask.jsonl", command: `"exit_plan_mode"`, hooks: []string{"sessionStart", "userPromptSubmitted", "preToolUse"}}
	env := support.NewEnv(t, 10*time.Minute)
	r := newServedRig(t, env, h.agent)
	d, _ := hookstyle.For(h.agent)
	events := h.events(t)
	for _, name := range h.hooks {
		f, err := hookstyle.Reduce(d, name, bytes.ReplaceAll(events[name], []byte("/Users/jamie/proj"), []byte(env.Cwd)), nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := r.Hook(f); err != nil {
			t.Fatal(err)
		}
		r.WaitHooksIdle(support.Quick)
	}
	r.Term.Open(&enginetest.Dialog{Screen: r.Term.MustCapture("detect/testdata/copilot/real-plan-review.txt")})
	r.Look()
	q := r.open(t, func(q *workspace.Request, offered bool) bool { return strings.Contains(q.Question, "Plan Ready") })
	if q.ResponseMode == "live" || q.Unanswerable == "" {
		t.Fatalf("offered %+v", q)
	}
	got := r.submit(t, "k1", pick(q, q.Choices[0].ID))
	if keys := r.Term.KeysSent(); got.State != "refused" || len(keys) != 0 {
		t.Fatalf("%+v, keys %q", got, keys)
	}
}
