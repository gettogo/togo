package terminal

import (
	"strings"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/wire"
	"github.com/gettogo/togo/helper/internal/workspace/store"
)

// openCalls are the shell commands the agent's record holds as asked and
// not finished: by call, the turn it is of and the whole command.
type openCalls map[string]openCall

type openCall struct{ turn, command string }

const maxOpenCalls = 64

func (calls *openCalls) take(it harness.Item) {
	if it.Kind != harness.KindTool || it.Tool == nil {
		return
	}
	b := it.Tool
	if b.State != harness.StateRunning && b.State != harness.StateWaiting || b.Subject == nil || b.Subject.Kind != wire.SubjectCommand {
		delete(*calls, it.ID)
		return
	}
	if *calls == nil {
		*calls = openCalls{}
	}
	if len(*calls) < maxOpenCalls || (*calls)[it.ID].command != "" {
		(*calls)[it.ID] = openCall{it.TurnID, b.Subject.Text}
	}
}

func (calls openCalls) turnEnded(turn string) {
	for id, c := range calls {
		if c.turn == turn {
			delete(calls, id)
		}
	}
}

// one reports whether command is asked by exactly one open call, and no
// other open call is one its dialog could be a part of.
func (calls openCalls) one(command string) bool {
	n, whole := 0, false
	for _, c := range calls {
		if strings.Contains(c.command, command) {
			n, whole = n+1, c.command == command
		}
	}
	return n == 1 && whole && len(calls) < maxOpenCalls
}

// unnamed says why approval a of the conversation is not offered although
// its dialog can be read: nothing but the dialog names the command, or it
// runs elsewhere than the conversation shows.
func (c *conv) unnamed(a wire.Approval) string {
	if a.Source == wire.SourceAsk {
		return ""
	}
	d, ok := provenCommand(a)
	switch {
	case !ok:
		return ""
	case !named(a.Inspection, d.command) && !c.calls.one(d.command):
		return typedUnnamed
	case !sameFolder(d.folder, c.cwd):
		return typedFolder
	}
	return ""
}

// sameFolder compares a folder as drawn with the conversation's. A dialog
// breaks a long one across rows, so spaces do not count; macOS names /tmp
// both ways.
func sameFolder(drawn, cwd string) bool {
	if drawn == "" || drawn == "." {
		return true
	}
	plain := func(s string) string {
		s = strings.TrimSuffix(strings.Join(strings.Fields(s), ""), "/")
		return strings.TrimPrefix(s, "/private")
	}
	return cwd != "" && plain(drawn) == plain(cwd)
}

// approvalRequest is approvalRequest for the conversation, which knows
// what the agent asked to run and where.
func (c *conv) approvalRequest(it harness.Item, a wire.Approval, known bool, prior *store.RequestUpdate) (request, bool) {
	r, ok := approvalRequest(it, a, known, prior, c.cwd)
	if ok && known && r.unanswerable == "" {
		if r.unanswerable = c.unnamed(a); r.unanswerable != "" {
			r.updates[0].ResponseMode = terminalOnly
		}
	}
	return r, ok
}
