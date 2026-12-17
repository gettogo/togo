package engine

import (
	"time"

	"github.com/gettogo/togo/helper/internal/session"
	"github.com/gettogo/togo/helper/internal/starts"
)

// track records a session seen in a listing or event and returns the one
// served for its id. Its adapter starts (version check, feeds) on first
// use or on its agent's first hook. It is installed while the registry of
// starts holds the id, so no start of it ends meanwhile: a later start
// than the one served ended the earlier one first (ended). Late word of
// an earlier or ended start installs nothing; it gets the one served, or
// nil. Never call it on the hub's goroutine, which may hold the id.
func (e *Engine) track(info session.Session) *sess {
	var s *sess
	var chat carriedChat
	under := e.starts.Under
	if !info.Managed {
		// Not a start of Togo's: someone else's tmux session stays out
		// of the registry, and nothing of it is ever announced.
		under = func(_ string, _ int, fn func(starts.Verdict)) { fn(starts.Current) }
	}
	under(info.ID, info.Run, func(v starts.Verdict) {
		e.mu.Lock()
		cur, ok := e.sessions[info.ID]
		e.mu.Unlock()
		if ok || v != starts.Current {
			s = cur
			return
		}
		// Built outside e.mu: the login PATH lookup can take a while.
		fresh := newSess(e, info)
		e.mu.Lock()
		if cur, ok := e.sessions[info.ID]; ok { // only without the registry's hold
			e.mu.Unlock()
			fresh.cancel()
			s = cur
			return
		}
		s = fresh
		e.sessions[info.ID] = s
		chat = e.carried[info.ID]
		s.queue, s.queueConv = chat.queue, chat.conv
		delete(e.carried, info.ID)
		e.mu.Unlock()
	})
	if s != nil {
		s.carry(chat.subs)
	}
	if len(chat.queue) > 0 {
		time.AfterFunc(drainWait, s.checkCarriedQueue)
	}
	return s
}
