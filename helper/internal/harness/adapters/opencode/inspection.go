package opencode

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/gettogo/togo/helper/internal/inspection"
	"github.com/gettogo/togo/helper/internal/wire"
)

// A pattern or resource can describe only part of a command. Require a
// lone target to equal the original input of this same shell call.
// Several targets need the command beside them. Keep only a bounded,
// inspected copy while the call is live. Never retain a raw tool input.
type shellCalls map[string]shellCall

type shellCall struct {
	session, message string
	digest           [sha256.Size]byte
	command          string
}

func (calls *shellCalls) remember(id, session, message, name string, raw json.RawMessage) {
	delete(*calls, id)
	if id == "" || session == "" || message == "" || (name != "bash" && name != "shell") {
		return
	}
	var input toolInput
	if json.Unmarshal(raw, &input) != nil || input.Command == "" {
		return
	}
	if *calls == nil {
		*calls = make(shellCalls)
	}
	call := shellCall{session: session, message: message, digest: sha256.Sum256([]byte(input.Command))}
	if i := inspection.New(wire.SubjectCommand, input.Command, wire.SourceHook); i != nil && inspection.Whole(i) && !i.Redacted {
		call.command = i.Text
	}
	(*calls)[id] = call
}

func (calls shellCalls) inspection(id, session, message, kind string, targets []string, metadata json.RawMessage, save []string) *wire.Inspection {
	call, ok := calls[id]
	if !ok || session != call.session || message != call.message {
		return nil
	}
	if len(targets) > 1 {
		// The list need not repeat redirections or shell operators. The
		// retained text must still be the exact input of this live call.
		if call.command == "" || sha256.Sum256([]byte(call.command)) != call.digest {
			return nil
		}
		return permissionScope(kind, targets, metadata, call.command, save)
	}
	if len(targets) != 1 || sha256.Sum256([]byte(targets[0])) != call.digest {
		return nil
	}
	return inspection.New(wire.SubjectCommand, targets[0], wire.SourceHook)
}

// permissionTarget is what a permission other than for one command covers, as
// the agent names it: its kind, every pattern, and the metadata that names
// what it touches. testdata/events.sse has one for a folder outside the
// project. Each is on a line of its own, and text that could be taken for
// another line is quoted.
//
// Metadata can also carry what would be written, such as an edit's diff.
// Only that content may be summarized in place of the target itself.
func permissionTarget(kind string, patterns []string, metadata json.RawMessage) *wire.Inspection {
	return permissionScope(kind, patterns, metadata, "", nil)
}

func permissionScope(kind string, patterns []string, metadata json.RawMessage, command string, save []string) *wire.Inspection {
	if kind == "" {
		return nil
	}
	lines := []string{"permission: " + oneLine(kind)}
	if command != "" {
		lines = append(lines, "command: "+oneLine(command))
	}
	for _, p := range patterns {
		lines = append(lines, "pattern: "+oneLine(p))
	}
	for _, rule := range save {
		lines = append(lines, "always: "+oneLine(rule))
	}
	var fields map[string]json.RawMessage
	missing := false
	var carried []string
	if json.Unmarshal(metadata, &fields) != nil && len(metadata) > 0 {
		carried = append(carried, "metadata")
		missing = true
	}
	for _, k := range slices.Sorted(maps.Keys(fields)) {
		raw := bytes.TrimSpace(fields[k])
		var text string
		switch {
		case string(raw) == "null":
			continue
		case len(raw) > 0 && (raw[0] == '{' || raw[0] == '['):
			carried = append(carried, oneLine(k))
			missing = missing || k != "files" && k != "diff"
			continue
		case json.Unmarshal(raw, &text) != nil:
			text = string(raw) // a number, true or false
		case strings.IndexFunc(text, wire.HiddenInCommand) >= 0:
			missing = missing || k != "diff"
			carried = append(carried, oneLine(k))
			continue
		}
		lines = append(lines, oneLine(k)+": "+oneLine(text))
	}
	if len(carried) > 0 {
		lines = append(lines, "also carries: "+strings.Join(carried, ", "))
	}
	i := inspection.New(wire.SubjectText, strings.Join(lines, "\n"), wire.SourceHook)
	if missing {
		i.OmittedBytes, i.OmittedUnknown = 1, true
	}
	return i
}

// oneLine is s as it is, or quoted when it holds a line break or starts
// like quoted text.
func oneLine(s string) string {
	if s == "" || s[0] == '"' || strings.ContainsAny(s, "\n\r") {
		return strconv.Quote(s)
	}
	return s
}

// OpenCode's saved rule can be broader than the exact command being
// approved now (e.g. "echo *" for a single shell invocation).
const alwaysDetail = "Allows future requests too. The saved rule may cover more than this request."
