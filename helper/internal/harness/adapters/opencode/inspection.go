package opencode

import (
	"crypto/sha256"
	"encoding/json"

	"github.com/gettogo/togo/helper/internal/inspection"
	"github.com/gettogo/togo/helper/internal/wire"
)

// A pattern or resource can describe only part of a command. Require
// the one target to equal the original input of this same shell call.
// Keep only a digest alongside the live tools, never a second raw input.
type shellCalls map[string]shellCall

type shellCall struct {
	session, message string
	digest           [sha256.Size]byte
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
	(*calls)[id] = shellCall{session, message, sha256.Sum256([]byte(input.Command))}
}

func (calls shellCalls) inspection(id, session, message string, targets []string) *wire.Inspection {
	call, ok := calls[id]
	if !ok || session != call.session || message != call.message || len(targets) != 1 ||
		sha256.Sum256([]byte(targets[0])) != call.digest {
		return nil
	}
	return inspection.New(wire.SubjectCommand, targets[0], wire.SourceHook)
}

// OpenCode's saved rule can be broader than the exact command being
// approved now (e.g. "echo *" for a single shell invocation).
const alwaysDetail = "Allows future requests too. The saved rule may cover more than this request."
