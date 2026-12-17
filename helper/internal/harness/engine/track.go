package engine

import (
	"time"

	"github.com/gettogo/togo/helper/internal/session"
)

// track records a session seen in a listing or event. Its adapter starts
// (version check, feeds) on first use or on its agent's first hook. A
// later start of the id (session.Session.Run, a restore) replaces the one
// served: the earlier start is forgotten first, as its removal would. It
// runs in turn with forgetting the id, so the clean-up of an earlier
// start never clears what the later one set up.
func (e *Engine) track(info session.Session) *sess {
	unlock := e.lifeOps.lock(info.ID)
	defer unlock()
	e.mu.Lock()
	s, ok := e.sessions[info.ID]
	e.mu.Unlock()
	if ok && s.info.Run >= info.Run {
		return s
	} else if ok {
		e.forgetLocked(info.ID, info.Run-1) // restored: the earlier start went
	}
	// Built outside e.mu: the login PATH lookup can take a while.
	fresh := newSess(e, info)
	e.mu.Lock()
	// Only this installs, under lifeOps: none was installed meanwhile.
	s = fresh
	e.sessions[info.ID] = s
	chat := e.carried[info.ID]
	s.queue, s.queueConv = chat.queue, chat.conv
	delete(e.carried, info.ID)
	e.mu.Unlock()
	s.carry(chat.subs)
	if len(chat.queue) > 0 {
		time.AfterFunc(drainWait, s.checkCarriedQueue)
	}
	return s
}
