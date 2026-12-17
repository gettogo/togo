package hookstyle

import (
	"encoding/json"
	"errors"
	"strings"

	claudehook "github.com/gettogo/togo/helper/internal/adapters/claude"
	"github.com/gettogo/togo/helper/internal/detect"
	"github.com/gettogo/togo/helper/internal/inspection"
	"github.com/gettogo/togo/helper/internal/local"
	"github.com/gettogo/togo/helper/internal/wire"
)

// Reduce turns one hook call into the local.hook params: the summary the
// helper acts on (status, approvals, pushes), read the way Claude Code's
// hooks are, and the redacted, normalized payload for the harness feeds.
// Events the summary has no field for travel as forward-only harness
// events. Errors never quote the payload.
func Reduce(d Dialect, event string, payload []byte, env map[string]string) (wire.HookForward, error) {
	if len(payload) > claudehook.MaxPayload {
		return wire.HookForward{}, errors.New("hookstyle: payload too large")
	}
	canon, norm, err := Normalize(d, event, payload)
	if err != nil {
		return wire.HookForward{}, err
	}
	ev, _, err := claudehook.Map(canon, norm, env)
	if err == nil && subagentOwn(canon, norm) {
		// A subagent's own prompt, tools, stop or session event is not
		// the session's: the summary would take its stop for the main
		// turn's end, and a background subagent's tools after the main
		// turn ended would set the session working again for good.
		err = claudehook.ErrUnsupported
	}
	switch {
	case errors.Is(err, claudehook.ErrUnsupported):
		var p struct {
			SessionID string `json:"session_id"`
			Cwd       string `json:"cwd"`
		}
		_ = json.Unmarshal(norm, &p)
		ev = wire.HookEvent{SessionID: claudehook.SessionID(env), Event: local.EventHarness, Cwd: p.Cwd}
		ev.Data.AgentSessionID = clip(p.SessionID, 128)
	case err != nil:
		return wire.HookForward{}, err
	}
	ev.Agent = d.Agent
	if canon == PermissionRequest {
		permissionSubject(&ev, norm)
	}
	return claudehook.Forward(ev, canon, norm), nil
}

// subagentOwn reports whether a normalized payload is a subagent's own
// hook: it names a parent agent other than its session (Copilot's
// parentAgentId). Only its permission requests and notifications reach
// the summary: the user is needed whoever asks.
func subagentOwn(canon string, norm json.RawMessage) bool {
	switch canon {
	case PermissionRequest, Notification:
		return false
	}
	var p struct {
		SessionID string `json:"session_id"`
		Parent    string `json:"parent_agent_id"`
	}
	return json.Unmarshal(norm, &p) == nil && p.Parent != "" && p.Parent != p.SessionID
}

// permissionSubject names what a permission request is about from the
// tool's own input, which knows each harness's tool names (Droid's
// Execute, Vibe's search_replace) better than the Claude mapping it went
// through.
func permissionSubject(ev *wire.HookEvent, norm json.RawMessage) {
	var p struct {
		ToolName  string          `json:"tool_name"`
		ToolInput json.RawMessage `json:"tool_input"`
	}
	if json.Unmarshal(norm, &p) != nil || p.ToolName == "" {
		return
	}
	_, _, subj := ToolTitle(p.ToolName, p.ToolInput)
	if subj == nil {
		return
	}
	var in struct {
		Command          json.RawMessage
		FilePath         string `json:"file_path"`
		Absolute         string `json:"absolute_path"`
		Path, URL, Query string
	}
	if json.Unmarshal(p.ToolInput, &in) != nil {
		return
	}
	var i *wire.Inspection
	switch subj.Kind {
	case wire.SubjectCommand:
		var cmd string
		var args []string
		if json.Unmarshal(in.Command, &cmd) == nil {
			i = inspection.New(subj.Kind, cmd, wire.SourceHook)
		} else if json.Unmarshal(in.Command, &args) == nil && len(args) > 0 {
			i = inspection.Arguments(subj.Kind, args)
		}
	case wire.SubjectFile:
		i = inspection.New(subj.Kind, firstOf(in.FilePath, in.Absolute, in.Path), wire.SourceHook)
	case wire.SubjectURL:
		i = inspection.New(subj.Kind, firstOf(in.URL, in.Query), wire.SourceHook)
	}
	if i == nil {
		return
	}
	ev.Data.Inspection = i
	if i.Redacted || subj.Validate() != nil {
		subj = detect.NewSubject(i.Kind, i.Text)
	}
	ev.Data.Subject = subj
	if subj != nil && subj.Kind == wire.SubjectCommand {
		ev.Data.Command = clip(subj.Text, wire.MaxDetail)
	}
}

// Blocks reports whether the hook for a canonical event may wait for an
// answer from the phone: only PermissionRequest, and only for harnesses
// whose hook output can allow or deny.
func Blocks(d Dialect, canon string) bool {
	return d.Answer != "" && canon == PermissionRequest
}

// Decision is what a blocking hook prints for an answer, or nil when the
// answer is neither allow nor deny, so the harness asks in the terminal.
func Decision(d Dialect, answer string) []byte {
	switch d.Answer {
	case AnswerPermissionRequest:
		return claudehook.Decision(answer)
	case AnswerPermissionDecision:
		var out map[string]any
		switch answer {
		case "Allow":
			out = map[string]any{"permissionDecision": "allow"}
		case "Deny", wire.DecisionDeny:
			out = map[string]any{"permissionDecision": "deny", "permissionDecisionReason": "Denied from Togo"}
		default:
			return nil
		}
		b, _ := json.Marshal(out)
		return b
	}
	return nil
}

// clip trims s to n runes and drops control characters.
func clip(s string, n int) string {
	var b strings.Builder
	count := 0
	for _, r := range s {
		if count == n {
			break
		}
		if r < 0x20 || r == 0x7f {
			continue
		}
		b.WriteRune(r)
		count++
	}
	return b.String()
}
