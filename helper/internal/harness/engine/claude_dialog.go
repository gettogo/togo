package engine

import (
	"github.com/gettogo/togo/helper/internal/detect"
	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/wire"
)

// QuestionDialog reports whether a prompt the pane watcher found is a step
// of Claude Code's question dialog (AskUserQuestion: one of its questions
// or its review) while the session shows that question as an open item.
// The item, and the one request the engine offers for it, stand for the
// whole dialog. Opened as screen approvals as well, each step closed the
// one before it as answered at the desk although nobody had answered, and
// a two-question dialog left four approval rows beside the question, the
// pending one not answerable from the phone.
//
// A screen request already linked to the item (opened for an earlier step,
// before the item arrived) is unlinked: the caller closes it, and the
// question is offered again as its own request.
//
// OpenCode's question dialog is paired the same way with the question its
// server reports (form_dialog.go): the answer goes to that question over
// HTTP, whatever the pane shows by then.
//
// Any other agent's dialog is answered as the screen prompt the watcher
// found.
func (e *Engine) QuestionDialog(session string, p detect.Prompt) bool {
	if !p.Ask && p.Form == nil {
		return false
	}
	e.mu.Lock()
	s := e.sessions[session]
	e.mu.Unlock()
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ad == nil {
		return false
	}
	answer := s.ad.Actions[harness.ActionAnswer]
	if p.Form != nil && !answeredOverHTTP(answer) || p.Form == nil && answer.Builtin != "claude_ask" {
		return false
	}
	for id, q := range s.needs.open {
		if p.Form != nil && !drawsForm(s.e.red, q, p.Form) || p.Form == nil && !takesText(&q) {
			continue
		}
		if req := s.needs.request[id]; req != "" && s.e.cfg.Approvals != nil {
			// Linked to a screen request opened for an earlier step (the
			// item arrived after it): the caller closes that request, and
			// the question is offered again on its own.
			for _, a := range s.e.cfg.Approvals.Pending(s.id) {
				if a.RequestID == req && a.Source == wire.SourceScreen {
					delete(s.needs.request, id)
				}
			}
		}
		return true
	}
	return false
}
