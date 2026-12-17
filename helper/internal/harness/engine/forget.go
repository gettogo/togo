package engine

import (
	"os"

	"github.com/gettogo/togo/helper/internal/harness/source"
	"github.com/gettogo/togo/helper/internal/wire"
)

// Forget stops serving a session and drops its state, on disk too: the
// session was removed.
func (e *Engine) Forget(id string) { e.forget(id, -1) }

// forgetRun forgets the session id's start run (session.Session.Run) and
// any before it. A later start, which a restore makes under the same id,
// stays served: the removal is late word, in whatever order it came.
func (e *Engine) forgetRun(id string, run int) { e.forget(id, run) }

func (e *Engine) forget(id string, run int) {
	unlock := e.lifeOps.lock(id)
	defer unlock()
	e.forgetLocked(id, run)
}

// forgetLocked is forget for a caller holding lifeOps for id.
func (e *Engine) forgetLocked(id string, run int) {
	s, later := e.unload(id, run)
	if later {
		return
	}
	if s != nil {
		s.mu.Lock()
		if h := s.hookStoreLocked(); h != nil {
			h.remove(true)
		}
		s.mu.Unlock()
	} else if p := hookStorePath(e.cfg.TogoHome, id); p != "" {
		_ = os.Remove(p)
	}
	e.forgetConversation(id)
	e.forgetExitFence(id)
	source.RemoveFollows(e.cfg.TogoHome, id)
	e.convCarry.take(id)
	unlock := e.endpointOps.lock(id)
	e.retireEndpoint(id)
	e.dropRelaunch(id)
	unlock()
}

// Unload stops serving a session and drops what the engine holds of it in
// memory, as the helper's exit does; what it keeps under run/ for a
// restart stays. Serving the session again restores from there.
func (e *Engine) Unload(id string) {
	unlock := e.lifeOps.lock(id)
	e.unload(id, -1)
	unlock()
	source.FlushFollowed() // what a mapper handed over is on disk for the next start
	e.convCarry.take(id)
	e.dropRelaunch(id)
}

// unload drops the session from memory. With run 0 or more, one serving a
// later start of the id stays, and later is true.
func (e *Engine) unload(id string, run int) (s *sess, later bool) {
	e.mu.Lock()
	s, ok := e.sessions[id]
	if ok && run >= 0 && s.info.Run > run {
		e.mu.Unlock()
		return nil, true
	}
	e.mu.Unlock()
	e.forgetEntered(id)
	e.mu.Lock()
	s, ok = e.sessions[id]
	if ok && run >= 0 && s.info.Run > run {
		e.mu.Unlock()
		return nil, true
	}
	delete(e.sessions, id)
	delete(e.carried, id)
	retireTarget(id)
	e.mu.Unlock()
	if ok {
		s.stop()
		e.menuMu.Lock()
		delete(e.catalogs, s)
		e.menuMu.Unlock()
	}
	e.log.Forget(id)
	e.cache.forget(id)
	source.Hooks.Forget(id)
	if !ok {
		return nil, false
	}
	return s, false
}

// removedRun is the start a removal is about (wire.SessionRemovedEvent).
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
