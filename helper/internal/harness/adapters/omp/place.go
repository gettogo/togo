package omp

import (
	"maps"
	"slices"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/redact"
	"github.com/gettogo/togo/helper/internal/wire"
)

// omp's bash tool can run its command in another folder (cwd) and with
// variables of its own (env, an object of names and values). Its approval
// dialog shows neither (detect/testdata/omp/v19/bash-cwd.txt), so the
// record's call says both. omp writes the call to its session file before
// it asks, and 19.8.4 also which call it asks about, and how that ended
// (testdata/bash-approval-19.jsonl).

// shellCall is the call with args as omp will run it. An argument of a
// shape no recording shows is not guessed at: the call is marked odd.
func shellCall(args map[string]any, folder string) *wire.ShellCall {
	c := &wire.ShellCall{Folder: folder}
	var ok bool
	if c.Command, ok = args["command"].(string); !ok {
		c.Odd = true
	}
	switch cwd := args["cwd"].(type) {
	case nil:
	case string:
		c.Cwd = cwd
	default:
		c.Odd = true
	}
	switch env := args["env"].(type) {
	case nil:
	case map[string]any:
		for _, name := range slices.Sorted(maps.Keys(env)) {
			value, ok := env[name].(string)
			if env[name] == nil && redact.SecretKey(name) {
				value, ok = redact.Marker, true // hidden before it was read
			}
			if !ok {
				// What the shell would get for it is not known.
				c.Odd = true
				continue
			}
			c.Env = append(c.Env, wire.CallVar{Name: name, Value: value})
		}
	default:
		c.Odd = true
	}
	return c
}

// callApproval notes that omp asks about a call, or how that ended.
func (s *session) callApproval(e map[string]any) []harness.Item {
	state := map[string]string{"tool_approval_requested": wire.CallAsked, "tool_approval_resolved": wire.CallSettled}[str(e, "customType")]
	it, ok := s.tools[str(obj(e["data"]), "toolCallId")]
	if state == "" || !ok || it.Tool.Call == nil || it.Tool.Call.Approval == state {
		return nil
	}
	b, c := *it.Tool, *it.Tool.Call
	c.Approval, b.Call = state, &c
	it.Tool = &b
	return []harness.Item{*it}
}
