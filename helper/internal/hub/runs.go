package hub

import (
	"github.com/gettogo/togo/helper/internal/session"
	"github.com/gettogo/togo/helper/internal/wire"
)

// A session id can be started again after its session went: a restore
// starts a new tmux session under it, with a higher count of starts
// (session.Session.Run). A removal names the start it is about; one about
// an earlier start than the hub published is late word (a listing taken
// before the restore) and is not published, so no consumer drops the
// state of the session that runs now. The highest count stays after a
// removal, for as long as the helper runs.

// noteRunLocked keeps the highest count of starts a session event named.
func (h *Hub) noteRunLocked(ev wire.Event) {
	if ev.Kind != wire.EventSession || ev.SessionID == nil {
		return
	}
	p, ok := ev.Payload.(wire.SessionEvent)
	if !ok {
		return
	}
	s, ok := p.Session.(session.Session)
	if !ok || s.Run <= h.runs[*ev.SessionID] {
		return
	}
	if h.runs == nil {
		h.runs = map[string]int{}
	}
	h.runs[*ev.SessionID] = s.Run
}

// lateRemovalLocked reports a removal of an earlier start of the session
// than one published.
func (h *Hub) lateRemovalLocked(kind string, sessionID *string, payload any) bool {
	if kind != wire.EventSessionRemoved || sessionID == nil {
		return false
	}
	run := 0
	switch p := payload.(type) {
	case wire.SessionRemovedEvent:
		run = p.Run
	case *wire.SessionRemovedEvent:
		if p != nil {
			run = p.Run
		}
	}
	return run < h.runs[*sessionID]
}

// Later reports whether a later start of the session id than run was
// published.
func (h *Hub) Later(id string, run int) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return run < h.runs[id]
}
