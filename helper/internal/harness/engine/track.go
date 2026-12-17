package engine

import (
	"context"
	"time"

	"github.com/gettogo/togo/helper/internal/session"
	"github.com/gettogo/togo/helper/internal/starts"
)

// session returns the tracked session, starting it on first use. A
// session that does not exist is session.ErrNotFound; one no adapter
// serves is returned with a nil adapter. When ctx ends first the caller
// goes on without it: the session is still built and started, for the
// next one that asks, until the helper stops.
func (e *Engine) session(ctx context.Context, id string) (*sess, error) {
	e.mu.Lock()
	s, ok := e.sessions[id]
	e.mu.Unlock()
	if ok {
		s.begin()
		return s, nil
	}
	if e.cfg.Sessions == nil {
		return nil, session.ErrNotFound
	}
	info, err := e.cfg.Sessions.Resolve(ctx, id)
	if err != nil {
		return nil, err
	}
	built := make(chan *sess, 1)
	go func() {
		s := e.track(info)
		if s != nil {
			s.begin()
		}
		built <- s
	}()
	select {
	case s = <-built:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	if s != nil {
		return s, nil
	}
	if err := e.ctx.Err(); err != nil {
		return nil, err
	}
	return nil, session.ErrNotFound
}

// track records a session seen in a listing or a look-up and returns the
// one served for its id. Its adapter starts (version check, feeds) on
// first use or on its agent's first hook. It is installed while the
// registry of starts holds the id, so no start of it ends meanwhile: a
// later start than the one served ended the earlier one first (ended).
// Late word of an earlier or ended start installs nothing; it gets the
// one served, or nil. Someone else's tmux session stays out of the
// registry. Never call it where the id is held: on the hub's goroutine,
// use installed.
func (e *Engine) track(info session.Session) *sess {
	if !info.Managed {
		return e.installed(info, starts.Current)
	}
	var s *sess
	e.starts.Under(info.ID, info.Run, func(v starts.Verdict) { s = e.installed(info, v) })
	return s
}

// installed is track for a caller that holds the id in the registry and
// has its verdict v: the hub, which delivers a session event of the
// current start while it holds the id (Observe).
func (e *Engine) installed(info session.Session, v starts.Verdict) *sess {
	e.mu.Lock()
	cur, ok := e.sessions[info.ID]
	e.mu.Unlock()
	if ok || v != starts.Current {
		return cur
	}
	// Built outside e.mu: the login PATH lookup can take a while.
	fresh := newSess(e, info)
	if e.ctx.Err() != nil { // built from look-ups the stop cut short
		fresh.cancel()
		return nil
	}
	e.mu.Lock()
	if cur, ok := e.sessions[info.ID]; ok { // only without the registry's hold
		e.mu.Unlock()
		fresh.cancel()
		return cur
	}
	e.sessions[info.ID] = fresh
	chat := e.carried[info.ID]
	fresh.queue, fresh.queueConv = chat.queue, chat.conv
	delete(e.carried, info.ID)
	e.mu.Unlock()
	fresh.carry(chat.subs)
	if len(chat.queue) > 0 {
		time.AfterFunc(drainWait, fresh.checkCarriedQueue)
	}
	return fresh
}
