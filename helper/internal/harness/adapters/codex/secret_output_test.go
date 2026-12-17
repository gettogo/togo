package codex

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/gettogo/togo/helper/internal/harness"
)

// Synthetic answers in the two functionCallOutput shapes from
// testdata/appserver-0167-items.jsonl. A fresh resume has no request
// record from which to recover the original isSecret flag.
const privateResult = `{"answers":{"scope":{"answers":["Local"]},"private":{"answers":["omit-me-answer"]}}}`

func TestRequestUserInputOutputStaysPrivateThroughReplay(t *testing.T) {
	for _, content := range []bool{false, true} {
		var output any = privateResult
		if content {
			output = []map[string]string{{"type": "input_text", "text": privateResult}}
		}
		item := map[string]any{"type": "functionCallOutput", "id": "ask-1", "name": "request_user_input", "output": output}
		other := map[string]any{"type": "functionCallOutput", "id": "render-1", "name": "render", "output": "rendered"}
		app := NewAppServer(harness.Env{SessionID: "s_private_live"})
		items, ops := mapJSON(t, app, mixedSecretRequest)
		checkPrivateQuestion(t, items, ops, false)
		items, ops = mapJSON(t, app, `{"method":"serverRequest/resolved","params":{"requestId":7}}`)
		checkPrivateQuestion(t, items, ops, true)
		for _, tool := range []map[string]any{item, other} {
			items, ops = agentEvent(t, app, "item/completed", map[string]any{
				"threadId": "t", "turnId": "turn-1", "item": tool,
			}, t0)
			if tool["id"] == "ask-1" {
				checkToolOutput(t, items, ops, "ask-1", "")
			} else {
				checkToolOutput(t, items, ops, "render-1", "rendered")
			}
		}

		const session = "s_private_resume"
		fresh := NewAppServer(harness.Env{SessionID: session})
		turn := map[string]any{"id": "turn-1", "status": "completed", "items": []any{item, other}}
		thread := map[string]any{"id": "t", "turns": []any{turn}}
		items, ops = agentEvent(t, fresh, "thread/resume", map[string]any{
			"result": map[string]any{"thread": thread},
		}, t0)
		unmarkLive(session)
		checkToolOutput(t, items, ops, "ask-1", "")
		checkToolOutput(t, items, ops, "render-1", "rendered")
	}
}

const privateToolStart = `{"session_id":"t","turn_id":"turn-1","hook_event_name":"PreToolUse","tool_name":"request_user_input","tool_use_id":"ask-1"}`

func privateToolEnd(response string) string {
	return `{"session_id":"t","turn_id":"turn-1","hook_event_name":"PostToolUse","tool_name":"request_user_input","tool_use_id":"ask-1","tool_response":` + response + `}`
}

func TestRequestUserInputHookOutputStaysPrivateAfterDisconnect(t *testing.T) {
	env := harness.Env{SessionID: "s_private_disconnect"}
	app := NewAppServer(env)
	mapJSON(t, app, `{"method":"thread/resume","params":{"result":{"thread":{"id":"t","turns":[]}}}}`)
	defer unmarkLive(env.SessionID)
	hooks := NewHooks(env)
	if out := run(hooks, hookRecs(privateToolStart)); len(out.items) != 0 {
		t.Fatal("hooks must stay quiet until the app-server disconnects")
	}
	mapJSON(t, app, mixedSecretRequest)
	items, ops := mapJSON(t, app, `{"method":"serverRequest/resolved","params":{"requestId":7}}`)
	checkPrivateQuestion(t, items, ops, true)
	mapJSON(t, app, `{"method":"rpc/closed"}`)
	out := run(hooks, hookRecs(privateToolEnd(privateResult)))
	checkToolOutput(t, out.items, out.ops, "ask-1", "")
}

func TestRequestUserInputHookOutputStaysPrivateWithoutAppServer(t *testing.T) {
	text, err := json.Marshal(privateResult)
	if err != nil {
		t.Fatal(err)
	}
	for _, response := range []string{privateResult, string(text)} {
		h := NewHooks(harness.Env{SessionID: "s_private_hooks"})
		out := run(h, hookRecs(
			privateToolStart, privateToolEnd(response),
			`{"session_id":"t","turn_id":"turn-1","hook_event_name":"PreToolUse","tool_name":"render","tool_use_id":"render-1"}`,
			`{"session_id":"t","turn_id":"turn-1","hook_event_name":"PostToolUse","tool_name":"render","tool_use_id":"render-1","tool_response":"rendered"}`,
		))
		checkToolOutput(t, out.items, out.ops, "ask-1", "")
		checkToolOutput(t, out.items, out.ops, "render-1", "rendered")
	}
}

func checkToolOutput(t *testing.T, items []harness.Item, ops []harness.Op, id, want string) {
	t.Helper()
	data, err := json.Marshal([]any{items, ops})
	if err != nil || bytes.Contains(data, []byte("omit-me-answer")) {
		t.Fatal("a private answer reached the transcript")
	}
	for _, item := range items {
		if item.ID == id && item.Tool != nil && item.Tool.State == harness.StateOK {
			if item.Tool.Output != want {
				t.Fatalf("unexpected output for %s", id)
			}
			return
		}
	}
	t.Fatalf("missing completed tool %s", id)
}
