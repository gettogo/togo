package engine

import (
	"context"
	"os"

	"github.com/gettogo/togo/helper/internal/harness/source"
)

// Forget stops serving a session and drops its state, on disk too: the
// session was removed.
func (e *Engine) Forget(id string) {
	if s := e.unload(id); s != nil {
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
	if keepFollows(context.Background(), e.cfg.Sessions, id) {
		// Removed because its tmux server went, yet a restore goes back
		// to what it followed: that stays on disk.
		source.FlushFollowed()
	} else {
		source.RemoveFollows(e.cfg.TogoHome, id)
	}
	e.convCarry.take(id)
	unlock := e.endpointOps.lock(id)
	e.retireEndpoint(id)
	e.dropRelaunch(id)
	unlock()
}

// ended forgets the starts of id up to upTo (starts.Registry). It runs
// while the registry holds the id: before a restore prepares the next
// start's endpoint, so what is cleared by id is all the earlier start's,
// and never while a later start is installed.
func (e *Engine) ended(id string, upTo int) {
	e.mu.Lock()
	s, ok := e.sessions[id]
	e.mu.Unlock()
	if ok && s.info.Run > upTo {
		return
	}
	e.Forget(id)
}

// Unload stops serving a session and drops what the engine holds of it in
// memory, as the helper's exit does; what it keeps under run/ for a
// restart stays. Serving the session again restores from there.
func (e *Engine) Unload(id string) {
	e.unload(id)
	source.FlushFollowed() // what a mapper handed over is on disk for the next start
	e.convCarry.take(id)
	e.dropRelaunch(id)
}

func (e *Engine) unload(id string) *sess {
	e.forgetEntered(id)
	e.mu.Lock()
	s, ok := e.sessions[id]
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
		return nil
	}
	return s
}
