package engine

import (
	"context"
	"os"
	"time"

	"github.com/gettogo/togo/helper/internal/harness/source"
)

// Forget stops serving a session and drops its state, on disk too: the
// session was removed.
func (e *Engine) Forget(id string) {
	e.clean(e.mark(id, -1))
}

// ended takes the end of the starts of id up to upTo (starts.Registry).
// It runs while the registry holds the id, so only the mark is done here;
// the clean, which waits for the session's lock, the server and tmux,
// runs on its own with the handles the mark took.
func (e *Engine) ended(id string, upTo int) {
	if g := e.mark(id, upTo); g.id != "" {
		go e.clean(g)
	}
}

// gone is what a mark detached from the engine for its clean: the session
// served, its endpoint's generation and the last start it covered.
type gone struct {
	id       string
	upTo     int
	s        *sess
	endpoint string
}

// mark detaches the session served under id, unless it is a start after
// upTo (-1 for any), and lets go of what is kept in memory or named by
// the id on disk (a file removed or read, never a wait on a process, tmux
// or another goroutine). It takes only locks that are never held across a
// wait: e.mu, menuMu, eps.mu and those of the log, the cache, the hook bus
// and the exit fences. Nothing of a later start exists yet, so what is
// named by the id is the earlier one's. It returns a zero gone when a
// later start is served.
func (e *Engine) mark(id string, upTo int) gone {
	g := gone{id: id, upTo: upTo}
	e.mu.Lock()
	s, ok := e.sessions[id]
	b := e.builds[id]
	if upTo >= 0 && (ok && s.info.Run > upTo || b != nil && b.run > upTo) {
		e.mu.Unlock()
		return gone{}
	}
	e.dropBuildLocked(id, upTo)
	delete(e.sessions, id)
	delete(e.carried, id)
	retireTarget(id)
	e.mu.Unlock()
	e.forgetEntered(id)
	if ok {
		g.s = s
		s.cancel()
		e.menuMu.Lock()
		delete(e.catalogs, s)
		e.menuMu.Unlock()
	} else {
		for _, p := range hookStorePaths(e.cfg.TogoHome, id, upTo) {
			_ = os.Remove(p)
		}
	}
	e.log.Forget(id)
	e.cache.forget(id)
	source.Hooks.Forget(id)
	e.forgetConversation(id)
	e.forgetExitFence(id)
	e.convCarry.take(id)
	g.endpoint = e.endpointGeneration(id)
	e.dropRelaunch(id)
	return g
}

// clean finishes what mark detached. It touches the handles it was given
// and, for what is named by the id (the endpoint, what the session
// followed), checks in one step with their replacement that they are
// still the ended start's.
func (e *Engine) clean(g gone) {
	if g.s != nil {
		g.s.stop()
		g.s.mu.Lock()
		if h := g.s.hookStoreLocked(); h != nil {
			h.remove(true) // its own file: hook stores are named by start
		}
		g.s.mu.Unlock()
	}
	e.settleFollows(g.id, g.upTo)
	unlock := e.endpointOps.lock(g.id)
	if g.upTo < 0 || e.endpointGeneration(g.id) == g.endpoint {
		e.retireEndpoint(g.id)
		e.dropRelaunch(g.id) // what a recovery meanwhile published
	}
	unlock()
}

// endpointGeneration names the endpoint the session has now: the one
// picked in this process, else the one its record on disk names, "" when
// none. A later start's endpoint has another.
func (e *Engine) endpointGeneration(id string) string {
	e.eps.mu.Lock()
	ep, ok := e.eps.byID[id]
	e.eps.mu.Unlock()
	if ok {
		return ep.generation
	}
	if record, err := e.readEndpointRecord(id); err == nil {
		return record.Generation
	}
	return ""
}

// endedSettler is a session list that runs a function only while no
// later start of an id than the one given has begun (session.Service).
type endedSettler interface {
	WhileEnded(ctx context.Context, id string, upTo int, fn func(restorable bool)) error
}

// settleFollows keeps what an ended session followed when it can be
// restored and removes it when not, unless a later start of the id began:
// then the records are that one's.
func (e *Engine) settleFollows(id string, upTo int) {
	keep := func(restorable bool) {
		if restorable {
			// Removed because its tmux server went, yet a restore goes
			// back to what it followed: that stays on disk.
			source.FlushFollowed()
		} else {
			source.RemoveFollows(e.cfg.TogoHome, id)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if c, ok := e.cfg.Sessions.(endedSettler); ok && upTo >= 0 {
		if err := c.WhileEnded(ctx, id, upTo, keep); err != nil {
			e.cfg.Logf("harness: %s: what it followed is kept: %v", id, err)
		}
		return
	}
	keep(keepFollows(ctx, e.cfg.Sessions, id))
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
	e.dropLaunchStream(id)
	e.forgetEntered(id)
	e.mu.Lock()
	s, ok := e.sessions[id]
	e.dropBuildLocked(id, -1)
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
