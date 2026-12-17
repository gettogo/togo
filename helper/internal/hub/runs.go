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
// state of the session that runs now. A later start is a replacement by
// itself: when its session event comes before any removal of the start
// it replaces, that removal is published first, so every consumer lets
// go of the earlier start whether or not the watcher ever reports it. That
// removal stays inside the process: the app would close a person's view
// of the session on it, and a subscriber sees only the session event,
// with the next seq.
// What the hub knows of each id stays for as long as the helper runs.

// eventLocked numbers one event, takes it in and queues it for the
// subscribers.
func (h *Hub) eventLocked(kind string, sessionID *string, payload any) wire.Event {
	h.seq++
	ev := wire.Event{Seq: h.seq, TS: wire.Stamp(h.clock()), Kind: kind, SessionID: sessionID, Payload: payload}
	h.noteRunLocked(ev)
	h.trackLocked(ev)
	for _, s := range h.subs {
		s.enqueue(ev)
	}
	return ev
}

// madeUpRemovalLocked takes in the removal of the start a later one
// replaces, for the hub's consumers only: it is not numbered, carries the
// seq of the last event subscribers saw, and is queued for none of them.
func (h *Hub) madeUpRemovalLocked(sessionID *string, run int) wire.Event {
	ev := wire.Event{Seq: h.seq, TS: wire.Stamp(h.clock()), Kind: wire.EventSessionRemoved, SessionID: sessionID,
		Payload: wire.SessionRemovedEvent{Run: run}}
	h.noteRunLocked(ev)
	h.trackLocked(ev)
	return ev
}

// noteRunLocked keeps the highest start a session event named, and the
// highest start a removal ended.
func (h *Hub) noteRunLocked(ev wire.Event) {
	if ev.SessionID == nil {
		return
	}
	id := *ev.SessionID
	if ev.Kind == wire.EventSessionRemoved {
		if h.gone == nil {
			h.gone = map[string]int{}
		}
		h.gone[id] = max(h.gone[id], removedRun(ev.Payload))
		return
	}
	if run, ok := sessionRun(ev.Kind, ev.Payload); ok {
		if known, seen := h.runs[id]; seen && run <= known {
			return
		}
		if h.runs == nil {
			h.runs = map[string]int{}
		}
		h.runs[id] = run
	}
}

// replacedLocked reports the start a session event replaces when no
// removal of it was published: an earlier start known and not ended.
func (h *Hub) replacedLocked(kind string, sessionID *string, payload any) (int, bool) {
	if sessionID == nil {
		return 0, false
	}
	run, ok := sessionRun(kind, payload)
	known, seen := h.runs[*sessionID]
	if !ok || !seen || run <= known {
		return 0, false
	}
	if g, ended := h.gone[*sessionID]; ended && g >= known {
		return 0, false
	}
	return known, true
}

// lateRemovalLocked reports a removal of an earlier start of the session
// than one published.
func (h *Hub) lateRemovalLocked(kind string, sessionID *string, payload any) bool {
	if kind != wire.EventSessionRemoved || sessionID == nil {
		return false
	}
	return removedRun(payload) < h.runs[*sessionID]
}

// Later reports whether a later start of the session id than run was
// published.
func (h *Hub) Later(id string, run int) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return run < h.runs[id]
}

func sessionRun(kind string, payload any) (int, bool) {
	if kind != wire.EventSession {
		return 0, false
	}
	p, ok := payload.(wire.SessionEvent)
	if !ok {
		return 0, false
	}
	s, ok := p.Session.(session.Session)
	return s.Run, ok
}

func removedRun(payload any) int {
	switch p := payload.(type) {
	case wire.SessionRemovedEvent:
		return p.Run
	case *wire.SessionRemovedEvent:
		if p != nil {
			return p.Run
		}
	}
	return 0
}
