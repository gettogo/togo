package local

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/approval"
	"github.com/gettogo/togo/helper/internal/wire"
)

// namedApprovals records which ask a question hook waits for.
type namedApprovals struct {
	*fakeApprovals
	tools []string
}

func (n *namedApprovals) WaitQuestion(context.Context, string, []string) (map[string]string, bool) {
	n.tools = append(n.tools, "?")
	return nil, false
}

func (n *namedApprovals) WaitQuestionFor(_ context.Context, _ string, _ []string, tool string) (map[string]string, bool) {
	n.tools = append(n.tools, tool)
	return nil, false
}

func preToolUse(t *testing.T, h *Handlers, tool string, prompts ...string) {
	t.Helper()
	var qs []map[string]string
	for _, p := range prompts {
		qs = append(qs, map[string]string{"question": p})
	}
	payload, _ := json.Marshal(map[string]any{"hook_event_name": "PreToolUse", "tool_name": "AskUserQuestion", "tool_use_id": tool,
		"tool_input": map[string]any{"questions": qs}})
	fwd := wire.HookForward{HookEvent: hookEv(EventTool, wire.HookData{Tool: "AskUserQuestion"}), Hook: "PreToolUse", Payload: payload}
	if _, err := call(t, h, wire.MethodLocalHook, fwd); err != nil {
		t.Fatal(err)
	}
}

// The PermissionRequest hook of an AskUserQuestion call does not carry its
// tool_use id; the PreToolUse hook of the same call before it does. The
// wait is for that very ask, the newest with the same questions, and each
// note names one wait only.
func TestAQuestionHookWaitsForTheAskItsToolNamed(t *testing.T) {
	h, _, ap, _ := setup()
	n := &namedApprovals{fakeApprovals: ap}
	h.Approvals = n
	id := sid
	ask := func(prompts ...string) {
		t.Helper()
		if _, err := call(t, h, wire.MethodLocalQuestion, wire.QuestionParams{SessionID: &id, Questions: prompts, TimeoutSec: 5}); err != nil {
			t.Fatal(err)
		}
	}
	preToolUse(t, h, "toolu_A", "Which branch?")
	preToolUse(t, h, "toolu_B", "Run the tests?")
	ask("Which branch?")
	ask("Which branch?")
	preToolUse(t, h, "toolu_C", "Which branch?")
	ask("Which branch?")
	// The second has no note left: the session names its asks, so it waits
	// untied.
	if got := []string{"toolu_A", approval.Untied, "toolu_C"}; len(n.tools) != 3 || n.tools[0] != got[0] || n.tools[1] != got[1] || n.tools[2] != got[2] {
		t.Fatalf("waits for %q, want %q", n.tools, got)
	}
}

// Two asks with the same questions both named before either's question
// hook waits: which dialog the next hook is cannot be told, so it waits
// for none by name, and an answer to either cannot reach the other.
func TestTwoAsksAlikeNamedTogetherNameNeither(t *testing.T) {
	h, _, ap, _ := setup()
	n := &namedApprovals{fakeApprovals: ap}
	h.Approvals = n
	id := sid
	preToolUse(t, h, "toolu_A", "Run the tests?")
	preToolUse(t, h, "toolu_B", "Run the tests?")
	if _, err := call(t, h, wire.MethodLocalQuestion, wire.QuestionParams{SessionID: &id, Questions: []string{"Run the tests?"}, TimeoutSec: 5}); err != nil {
		t.Fatal(err)
	}
	if len(n.tools) != 1 || n.tools[0] != approval.Untied {
		t.Fatalf("waits for %q, want one untied", n.tools)
	}
}

// A note lasts until its call is done, the session ends, or the question
// hook's own timeout passes; a session with none keeps no entry.
func TestAnAskNoteHasAnEnd(t *testing.T) {
	now := time.Unix(1000, 0)
	for name, end := range map[string]func(h *Handlers){
		"done": func(h *Handlers) {
			payload, _ := json.Marshal(map[string]any{"hook_event_name": "PostToolUse", "tool_name": "AskUserQuestion", "tool_use_id": "toolu_A"})
			fwd := wire.HookForward{HookEvent: hookEv(EventToolDone, wire.HookData{Tool: "AskUserQuestion"}), Hook: "PostToolUse", Payload: payload}
			if _, err := call(t, h, wire.MethodLocalHook, fwd); err != nil {
				t.Fatal(err)
			}
		},
		"session end": func(h *Handlers) {
			if _, err := call(t, h, wire.MethodLocalHook, hookEv(EventEnd, wire.HookData{})); err != nil {
				t.Fatal(err)
			}
		},
		"timeout": func(*Handlers) { now = now.Add(askNoteLife) },
	} {
		t.Run(name, func(t *testing.T) {
			now = time.Unix(1000, 0)
			h, _, ap, _ := setup()
			h.Clock = func() time.Time { return now }
			n := &namedApprovals{fakeApprovals: ap}
			h.Approvals = n
			preToolUse(t, h, "toolu_A", "Run the tests?")
			end(h)
			id := sid
			if _, err := call(t, h, wire.MethodLocalQuestion, wire.QuestionParams{SessionID: &id, Questions: []string{"Run the tests?"}, TimeoutSec: 5}); err != nil {
				t.Fatal(err)
			}
			// The session still names its asks, unless it ended: then a
			// hook after it is version 1's, without a name.
			want := approval.Untied
			if name == "session end" {
				want = ""
			}
			if len(n.tools) != 1 || n.tools[0] != want {
				t.Fatalf("waits for %q after the note ended, want %q", n.tools, want)
			}
			h.mu.Lock()
			_, kept := h.asks[sid]
			h.mu.Unlock()
			if kept {
				t.Fatal("an empty entry is kept")
			}
		})
	}
}
