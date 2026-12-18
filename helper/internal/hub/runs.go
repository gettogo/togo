package hub

import (
	"github.com/gettogo/togo/helper/internal/session"
	"github.com/gettogo/togo/helper/internal/starts"
	"github.com/gettogo/togo/helper/internal/wire"
)

// A session id can be started again after its session went: a restore
// starts a new tmux session under it with a higher start
// (session.Session.Run). The registry of starts decides which start an
// event is about. A session event goes out only for the current start,
// numbered and built while the registry holds the id, so the state an
// earlier start left here is cleared before the payload is built. A
// removal ends its start and goes out unless a later start is known: the
// app closes a person's view of the session on it.

// emitStart publishes an event about a managed session's start run.
func (h *Hub) emitStart(kind, id string, run int, build func() any) {
	if kind == wire.EventSessionRemoved {
		h.starts.End(id, run)
	}
	h.starts.Under(id, run, func(v starts.Verdict) {
		if kind == wire.EventSession && v != starts.Current {
			return
		}
		if cur, _ := h.starts.Current(id); run < cur {
			return
		}
		h.emitNow(kind, &id, build)
		switch kind {
		case wire.EventSession:
			h.starts.Shown(id, run) // a removal of the id is owed from now on
		case wire.EventSessionRemoved:
			h.starts.Paid(id, run) // sent: what was owed is paid
		}
	})
}

// ended lets go of what the hub kept for the starts of id up to upTo: its
// status, exit, mute and activity were the earlier process's, and so are
// the agent's requests it tracks as open, whose closes the approval
// store announces once the id is let go. It takes h.mu and the tracker's lock,
// both held for memory only.
func (h *Hub) ended(id string, _ int) {
	h.mu.Lock()
	delete(h.sessions, id)
	for rid, a := range h.approvals {
		if a.SessionID != nil && *a.SessionID == id && a.Source != wire.SourceAsk {
			delete(h.approvals, rid) // asks stay open: a script waits on them
		}
	}
	h.mu.Unlock()
	h.activity.Forget(id)
}

// startOf reports the start an event is about, when it is one of a
// managed session's.
func startOf(kind string, payload any) (int, bool) {
	switch kind {
	case wire.EventSession:
		p, ok := payload.(wire.SessionEvent)
		if !ok {
			return 0, false
		}
		s, ok := p.Session.(session.Session)
		return s.Run, ok && s.Managed
	case wire.EventSessionRemoved:
		switch p := payload.(type) {
		case wire.SessionRemovedEvent:
			return p.Run, true
		case *wire.SessionRemovedEvent:
			if p != nil {
				return p.Run, true
			}
		}
		return 0, true
	}
	return 0, false
}
