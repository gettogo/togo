package local

import (
	"context"
	"encoding/json"
	"testing"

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
	if got := []string{"toolu_A", "", "toolu_C"}; len(n.tools) != 3 || n.tools[0] != got[0] || n.tools[1] != got[1] || n.tools[2] != got[2] {
		t.Fatalf("waits for %q, want %q", n.tools, got)
	}
}
