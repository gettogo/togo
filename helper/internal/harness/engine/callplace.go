package engine

import (
	"maps"
	"slices"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/inspection"
	"github.com/gettogo/togo/helper/internal/wire"
)

// sendableTool redacts t and holds it to the limits of an item.
func sendableTool(red harness.Redactor, t *harness.ToolBody) {
	t.Title = clipRunes(red.String(t.Title), harness.MaxTitle)
	t.Output = tailBytes(red.String(t.Output), harness.MaxToolOutput)
	if t.Subject != nil {
		t.Subject = sendableSubject(*t.Subject, red.String(t.Subject.Text))
	}
	if t.Call != nil {
		p := inspection.PlaceOf(*t.Call)
		t.Cwd, t.Env, t.PlaceCut = p.Cwd, p.Env.Vars(), p.PlaceCut
	}
}

// callApprovals is an approval store that ties a shell command's dialog to
// the call it is for.
type callApprovals interface {
	ShellCalls(sessionID string, calls []wire.ShellCall)
}

// openCall is a shell call without a result, and whether it is the main
// conversation's.
type openCall struct {
	call wire.ShellCall
	main bool
}

// noteCallsLocked keeps the shell calls that have no result yet, and tells
// the approval store when they change. A call ends with its result, with
// the turn it was left in once the user goes on, or with the agent.
func (s *sess) noteCallsLocked(items []harness.Item) {
	store, ok := s.e.cfg.Approvals.(callApprovals)
	if !ok {
		return
	}
	changed := false
	drop := func(gone func(string, openCall) bool) {
		n := len(s.calls)
		maps.DeleteFunc(s.calls, gone)
		changed = changed || len(s.calls) != n
	}
	for _, it := range items {
		switch {
		case it.Kind == harness.KindUser && it.Parent == "" && it.User != nil && !it.User.Queued:
			drop(func(_ string, c openCall) bool { return c.main })
		case it.Kind != harness.KindTool || it.Tool == nil || it.Tool.Call == nil:
		case it.Tool.State != harness.StateRunning && it.Tool.State != harness.StateWaiting:
			drop(func(id string, _ openCall) bool { return id == it.ID })
		default:
			if s.calls == nil {
				s.calls = map[string]openCall{}
			}
			s.calls[it.ID], changed = openCall{call: *it.Tool.Call, main: it.Parent == ""}, true
		}
	}
	switch {
	case !changed:
	case s.restoring:
		// What the past left open on the way to now is nobody's request.
		s.callsHeld = true
	default:
		s.tellCallsLocked(store)
	}
}

// tellHeldCallsLocked names the calls a replay ended with.
func (s *sess) tellHeldCallsLocked() {
	if store, ok := s.e.cfg.Approvals.(callApprovals); ok && s.callsHeld {
		s.tellCallsLocked(store)
	}
}

func (s *sess) tellCallsLocked(store callApprovals) {
	s.callsHeld = false
	calls := make([]wire.ShellCall, 0, len(s.calls))
	for _, id := range slices.Sorted(maps.Keys(s.calls)) {
		calls = append(calls, s.calls[id].call)
	}
	store.ShellCalls(s.id, calls)
}

// forgetCallsLocked drops the calls of an agent that exited.
func (s *sess) forgetCallsLocked() {
	if store, ok := s.e.cfg.Approvals.(callApprovals); ok && len(s.calls) > 0 {
		s.calls = nil
		s.tellCallsLocked(store)
	}
}
