// Package claude translates Claude Code hook and status line payloads into
// Togo hook events. Field names follow the Claude Code hooks reference
// (code.claude.com/docs/en/hooks: common input fields, PreToolUse,
// PermissionRequest, Notification, Stop, StopFailure, SessionStart,
// SessionEnd) and the status line
// reference (code.claude.com/docs/en/statusline: model.display_name,
// context_window.used_percentage, cost.total_cost_usd). Only the fields the
// helper uses are read into the HookEvent; Forward adds the redacted raw
// payload for the harness adapter's feeds.
package claude

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/gettogo/togo/helper/internal/detect"
	"github.com/gettogo/togo/helper/internal/harness/redact"
	"github.com/gettogo/togo/helper/internal/inspection"
	"github.com/gettogo/togo/helper/internal/local"
	"github.com/gettogo/togo/helper/internal/session"
	"github.com/gettogo/togo/helper/internal/wire"
)

const (
	// MaxPayload bounds what a hook reads from stdin.
	MaxPayload = 1 << 20

	agentName   = "claude"
	maxTool     = 64
	maxCommand  = 1024
	maxMessage  = wire.MaxBody
	maxModel    = 80
	maxDetail   = wire.MaxExitDetail
	approveText = "Allow"
	denyText    = "Deny"
)

// Statusline is the pseudo event name for the status line command.
const Statusline = "statusline"

// Output is what the hook prints for Claude Code, apart from a blocking
// permission decision, which the caller builds with Decision.
type Output struct {
	// Text is printed to stdout; only the status line has any.
	Text string
}

type payload struct {
	SessionID        string          `json:"session_id"`
	Cwd              string          `json:"cwd"`
	ToolName         string          `json:"tool_name"`
	ToolInput        json.RawMessage `json:"tool_input"`
	Message          string          `json:"message"`
	NotificationType string          `json:"notification_type"`
	LastAssistant    string          `json:"last_assistant_message"`
	Model            json.RawMessage `json:"model"`
	Workspace        struct {
		CurrentDir string `json:"current_dir"`
	} `json:"workspace"`
	ContextWindow struct {
		UsedPercentage *float64 `json:"used_percentage"`
	} `json:"context_window"`
	Cost struct {
		TotalCostUSD *float64 `json:"total_cost_usd"`
	} `json:"cost"`
}

// ErrUnsupported is returned for events this adapter does not map.
var ErrUnsupported = errors.New("claude: unsupported event")

// Map reduces one hook invocation to a HookEvent. sessionId comes from
// TOGO_SESSION and is nil outside a managed session. Errors never quote the
// payload.
func Map(event string, stdin []byte, env map[string]string) (wire.HookEvent, Output, error) {
	if len(stdin) > MaxPayload {
		return wire.HookEvent{}, Output{}, errors.New("claude: payload too large")
	}
	if event == "StopFailure" || event == "SessionEnd" {
		return mapExit(event, stdin, env), Output{}, nil
	}
	var p payload
	if err := json.Unmarshal(stdin, &p); err != nil {
		return wire.HookEvent{}, Output{}, errors.New("claude: malformed payload")
	}
	ev := wire.HookEvent{Agent: agentName, SessionID: SessionID(env), Cwd: p.Cwd}
	ev.Data.AgentSessionID = clean(p.SessionID, 128)
	var out Output
	switch event {
	case "UserPromptSubmit":
		ev.Event = local.EventPrompt
	case "PreToolUse":
		ev.Event, ev.Data.Tool = local.EventTool, clean(p.ToolName, maxTool)
		ev.Data.Input, ev.Data.Edit = shellInput(p.ToolName, p.ToolInput), fileEdit(p.ToolName, p.ToolInput)
	case "PostToolUse", "PostToolUseFailure":
		ev.Event, ev.Data.Tool = local.EventToolDone, clean(p.ToolName, maxTool)
	case "PermissionRequest":
		ev.Event, ev.Data.Tool = local.EventPermission, clean(p.ToolName, maxTool)
		if p.ToolName == "AskUserQuestion" {
			// A question, not a permission: the question item shows and
			// answers it, so no approval opens.
			ev.Event = local.EventHarness
			break
		}
		ev.Data.Input, ev.Data.Edit = shellInput(p.ToolName, p.ToolInput), fileEdit(p.ToolName, p.ToolInput)
		kind := detect.SubjectKindForTool(p.ToolName)
		if i := inspection.New(kind, target(p.ToolInput), wire.SourceHook); i != nil {
			ev.Data.Inspection = i
			ev.Data.Command = clean(i.Text, maxCommand)
			ev.Data.Subject = detect.NewSubject(kind, i.Text)
		}
	case "Notification":
		ev.Data.Message = clean(p.Message, maxMessage)
		switch p.NotificationType {
		case "permission_prompt":
			ev.Event = local.EventPermission
		case "idle_prompt":
			// "Claude is waiting for your input" after about a minute at
			// the prompt: idle, not a request.
			ev.Event = local.EventIdle
		case "elicitation_dialog", "elicitation_url_dialog", "agent_needs_input":
			ev.Event = local.EventAttention
		default:
			ev.Event = local.EventNotify
		}
	case "Stop":
		ev.Event, ev.Data.Message = local.EventStop, clean(p.LastAssistant, maxMessage)
	case "SubagentStart", "SubagentStop", "PreCompact", "PostCompact", "TaskCreated", "TaskCompleted":
		// Only the harness adapter reads these.
		ev.Event = local.EventHarness
	case "SessionStart":
		ev.Event, ev.Data.Model = local.EventStart, model(p.Model)
	case Statusline:
		ev.Event = local.EventMeta
		ev.Data.Model = model(p.Model)
		ev.Data.ContextPercent = percent(p.ContextWindow.UsedPercentage)
		if c := p.Cost.TotalCostUSD; c != nil && *c >= 0 {
			v := *c
			ev.Data.CostUSD = &v
		}
		if ev.Cwd == "" {
			ev.Cwd = p.Workspace.CurrentDir
		}
		out.Text = statusText(ev.Data)
	default:
		return wire.HookEvent{}, Output{}, fmt.Errorf("%w %q", ErrUnsupported, clean(event, 40))
	}
	return ev, out, nil
}

// mapExit maps StopFailure and SessionEnd. Their payloads have not been
// pinned against a real capture, so they are read leniently: each field is
// taken as a string, any other JSON value as its text, and a payload that
// cannot be read at all still ends or fails the session, because dropping
// the event would let the session read as done.
func mapExit(event string, stdin []byte, env map[string]string) wire.HookEvent {
	var obj map[string]json.RawMessage
	_ = json.Unmarshal(stdin, &obj)
	ev := wire.HookEvent{Agent: agentName, SessionID: SessionID(env), Cwd: clean(text(obj["cwd"]), 4096)}
	ev.Data.AgentSessionID = clean(text(obj["session_id"]), 128)
	if event == "SessionEnd" {
		switch text(obj["reason"]) {
		case "clear", "resume":
			// The conversation changes but the process keeps running;
			// SessionStart follows. Recorded as a meta event, which
			// changes nothing.
			ev.Event = local.EventMeta
		default:
			ev.Event = local.EventEnd
		}
		return ev
	}
	ev.Event = local.EventFailure
	if usageLimit(text(obj["error"])) {
		ev.Event = local.EventUsageLimit
	}
	// last_assistant_message holds the API error text here, not a reply
	// from the model.
	line, _, _ := strings.Cut(detect.CleanLine(firstNonEmpty(text(obj["last_assistant_message"]), text(obj["error_details"]))), "\n")
	ev.Data.Message = clean(line, maxDetail)
	return ev
}

// text is a JSON string's value, or the compact text of any other value,
// bounded by MaxPayload; null and absent are "".
func text(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var b bytes.Buffer
	if json.Compact(&b, raw) != nil || b.String() == "null" {
		return ""
	}
	return b.String()
}

// usageLimit reports whether a StopFailure error type names a rate or
// usage limit.
func usageLimit(errType string) bool {
	return errType == "rate_limit"
}

// SessionID returns the managed session id from TOGO_SESSION, or nil.
func SessionID(env map[string]string) *string {
	id := env["TOGO_SESSION"]
	if managed, err := session.ValidateID(id); err != nil || !managed {
		return nil
	}
	return &id
}

// AskFor builds the local.ask a blocking PermissionRequest hook sends.
func AskFor(ev wire.HookEvent, timeoutSec int) wire.AskParams {
	title := "Allow " + firstNonEmpty(ev.Data.Tool, "tool")
	return wire.AskParams{
		Inspection: ev.Data.Inspection,
		SessionID:  ev.SessionID,
		Title:      clean(title, wire.MaxTitle),
		Options:    []string{approveText, denyText},
		TimeoutSec: timeoutSec,
	}
}

// Decision returns the PermissionRequest hook output for an ask answer, or
// nil when the answer is neither allow nor deny, so Claude Code shows its
// own prompt.
func Decision(answer string) []byte {
	var d map[string]any
	switch answer {
	case approveText:
		d = map[string]any{"behavior": "allow"}
	case denyText, wire.DecisionDeny:
		d = map[string]any{"behavior": "deny", "message": "Denied from Togo"}
	default:
		return nil
	}
	b, _ := json.Marshal(map[string]any{
		"hookSpecificOutput": map[string]any{"hookEventName": "PermissionRequest", "decision": d},
	})
	return b
}

// target names what a tool call touches without forwarding the rest of its
// input: the shell command, the file path for file tools, or the URL.
func target(raw json.RawMessage) string {
	var in struct {
		Command  string `json:"command"`
		FilePath string `json:"file_path"`
		Notebook string `json:"notebook_path"`
		URL      string `json:"url"`
		Path     string `json:"path"`
		Pattern  string `json:"pattern"`
		Query    string `json:"query"`
	}
	if json.Unmarshal(raw, &in) != nil {
		return ""
	}
	// The thing the tool acts on, so the phone can say what is asked:
	// a command, a file, a URL, then what a search looks for.
	for _, s := range []string{in.Command, in.FilePath, in.Notebook, in.URL, in.Pattern, in.Query, in.Path} {
		if s != "" {
			return s
		}
	}
	return ""
}

// maxInput bounds the exact command a hook passes on; a longer one does
// not fit a dialog on any screen.
const maxInput = wire.MaxInspectionBytes

// shellInput is the exact command of a Bash tool call, as Claude Code
// draws it in its permission dialog, or "" for any other tool. A command
// holding something shaped like a key or token is not passed on at all:
// no secret leaves the adapter, and a request shows such a command only
// masked, which is not the command a person could approve from away.
func shellInput(tool string, raw json.RawMessage) string {
	var in struct {
		Command string `json:"command"`
	}
	if tool != "Bash" || json.Unmarshal(raw, &in) != nil || len(in.Command) > maxInput || !utf8.ValidString(in.Command) ||
		redact.String(in.Command) != in.Command {
		return ""
	}
	return in.Command
}

// fileEdit is the change of an Edit or Write tool call, as Claude Code
// draws it in its permission dialog, or nil. Only sums of the text go on:
// a file's content never leaves the adapter.
func fileEdit(tool string, raw json.RawMessage) *wire.FileEdit {
	var in struct {
		Path    string `json:"file_path"`
		Old     string `json:"old_string"`
		New     string `json:"new_string"`
		All     bool   `json:"replace_all"`
		Content string `json:"content"`
	}
	if (tool != "Edit" && tool != "Write") || json.Unmarshal(raw, &in) != nil || in.Path == "" || len(in.Path) > maxInput ||
		!utf8.ValidString(in.Path) || redact.String(in.Path) != in.Path {
		return nil
	}
	e := wire.EditOf(in.Path, in.Old, in.New, in.All)
	if tool == "Write" {
		e = wire.WriteOf(in.Path, in.Content)
	}
	return &e
}

// model reads either the SessionStart string or the status line object.
func model(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return clean(s, maxModel)
	}
	var o struct {
		ID          string `json:"id"`
		DisplayName string `json:"display_name"`
	}
	if json.Unmarshal(raw, &o) == nil {
		return clean(firstNonEmpty(o.DisplayName, o.ID), maxModel)
	}
	return ""
}

func percent(p *float64) *float64 {
	if p == nil || *p < 0 || *p > 100 {
		return nil
	}
	v := *p
	return &v
}

func statusText(d wire.HookData) string {
	var parts []string
	if d.Model != "" {
		parts = append(parts, d.Model)
	}
	if d.ContextPercent != nil {
		parts = append(parts, fmt.Sprintf("%.0f%%", *d.ContextPercent))
	}
	return strings.Join(parts, " ")
}

func firstNonEmpty(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return a
	}
	return b
}

// clean trims s to n runes and drops control characters.
func clean(s string, n int) string {
	var b strings.Builder
	count := 0
	for _, r := range s {
		if count == n {
			break
		}
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0) || r == '�' {
			if r == '\n' || r == '\t' {
				r = ' '
			} else {
				continue
			}
		}
		b.WriteRune(r)
		count++
	}
	return strings.TrimSpace(b.String())
}
