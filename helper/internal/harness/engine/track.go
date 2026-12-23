package engine

import (
	"context"
	"time"

	"github.com/gettogo/togo/helper/internal/harness/source"
	"github.com/gettogo/togo/helper/internal/session"
	"github.com/gettogo/togo/helper/internal/starts"
)

// backgroundResolve bounds the look-up of a session no client waits for.
const backgroundResolve = 5 * time.Second

// building is a session whose look-ups (its pane, its endpoint, the login
// PATH, version commands) still run. It is recorded in the order of the
// hub's events and installed when they end, unless its start ended
// meanwhile. They can take many seconds, so nobody waits for them holding
// the registry's or the hub's lock.
type building struct {
	run  int
	stop context.CancelFunc
	done chan struct{}
	// s is the session installed, nil for none; read it after done.
	s *sess
}

// session returns the tracked session, starting it on first use. A
// session that does not exist is session.ErrNotFound; one no adapter
// serves is returned with a nil adapter. A caller whose ctx ends while the
// session is built leaves it built and not started: only a caller that is
// still there uses it.
func (e *Engine) session(ctx context.Context, id string) (*sess, error) {
	s, b, err := e.find(ctx, id)
	if err != nil {
		return nil, err
	}
	return e.begun(ctx, s, b)
}

// sessionLater is session for work of the helper's own: only the look-up
// of the session is bounded, and the build is waited for until the stop.
func (e *Engine) sessionLater(id string) (*sess, error) {
	ctx, cancel := context.WithTimeout(e.ctx, backgroundResolve)
	s, b, err := e.find(ctx, id)
	cancel()
	if err != nil {
		return nil, err
	}
	return e.begun(e.ctx, s, b)
}

// find returns the session served for id, or its build, begun when there
// is none.
func (e *Engine) find(ctx context.Context, id string) (*sess, *building, error) {
	e.mu.Lock()
	s, b := e.sessions[id], e.builds[id]
	e.mu.Unlock()
	if s != nil || b != nil {
		return s, b, nil
	}
	if e.cfg.Sessions == nil {
		return nil, nil, session.ErrNotFound
	}
	info, err := e.cfg.Sessions.Resolve(ctx, id)
	if err != nil {
		// The hub may have told of the session meanwhile: what it recorded
		// answers for a look-up that failed.
		e.mu.Lock()
		s, b = e.sessions[id], e.builds[id]
		e.mu.Unlock()
		if s != nil || b != nil {
			return s, b, nil
		}
		return nil, nil, err
	}
	s, b = e.tracked(info)
	return s, b, nil
}

// begun waits for the build b, when there is one, and starts the session
// unless ctx ended.
func (e *Engine) begun(ctx context.Context, s *sess, b *building) (*sess, error) {
	s, _, err := e.claimed(ctx, s, b, nil)
	if err != nil {
		return nil, err
	}
	s.askOnce.Do(func() {
		if s.asked != nil {
			close(s.asked)
		}
	})
	s.begin()
	return s, nil
}

// built waits for the build b, when there is one, and starts nothing.
func (e *Engine) built(ctx context.Context, s *sess, b *building) (*sess, error) {
	if s == nil && b != nil {
		select {
		case <-b.done:
			s = b.s
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if s == nil {
		if err := e.ctx.Err(); err != nil {
			return nil, err
		}
		return nil, session.ErrNotFound
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return s, nil
}

// Delivered is called when a hook payload for a session arrived, so the
// session's feeds run even before the app asks. The hook command has its
// answer when this returns, at most a few seconds later. The bus counts the
// payload as unread until the session's readers are declared, however long
// the build takes, so a helper on its way out still waits for it.
func (e *Engine) Delivered(id string) {
	started := source.Hooks.Starting(id)
	settled := make(chan struct{})
	go func() {
		defer close(settled)
		defer started()
		_, _ = e.sessionLater(id)
	}()
	select {
	case <-settled:
	case <-time.After(backgroundResolve):
	case <-e.launching.Done(): // the helper stops: the drain waits instead
	}
}

// track is tracked for a caller that waits until the session is built.
func (e *Engine) track(info session.Session) *sess {
	s, b := e.tracked(info)
	if s == nil && b != nil {
		<-b.done
		s = b.s
	}
	return s
}

// tracked records a session seen in a listing or a look-up and returns the
// one served for its id, or its build. Its adapter starts (version check,
// feeds) on first use or on its agent's first hook. It is recorded while
// the registry of starts holds the id, so no start of it ends meanwhile: a
// later start than the one served ended the earlier one first (ended).
// Late word of an earlier or ended start records nothing; it gets what is
// there, or nil. Someone else's tmux session stays out of the registry.
// Never call it where the id is held: on the hub's goroutine, use observed.
func (e *Engine) tracked(info session.Session) (s *sess, b *building) {
	if !info.Managed {
		return e.observed(info, starts.Current)
	}
	e.starts.Under(info.ID, info.Run, func(v starts.Verdict) { s, b = e.observed(info, v) })
	return s, b
}

// observed is tracked for a caller that holds the id in the registry and
// has its verdict v: the hub, which delivers a session event of the
// current start while it holds the id (Observe). It never waits.
func (e *Engine) observed(info session.Session, v starts.Verdict) (*sess, *building) {
	e.mu.Lock()
	defer e.mu.Unlock()
	s, b := e.sessions[info.ID], e.builds[info.ID]
	if s != nil || b != nil || v != starts.Current || e.ctx.Err() != nil {
		return s, b
	}
	ctx, stop := context.WithCancel(e.ctx)
	b = &building{run: info.Run, stop: stop, done: make(chan struct{})}
	if e.builds == nil {
		e.builds = map[string]*building{}
	}
	e.builds[info.ID] = b
	go e.build(ctx, b, info)
	return nil, b
}

// build runs a session's look-ups and installs it, unless its start ended
// or the helper stopped before they did.
func (e *Engine) build(ctx context.Context, b *building, info session.Session) {
	defer close(b.done)
	fresh := newSess(ctx, b.stop, e, info)
	e.mu.Lock()
	if e.builds[info.ID] != b || ctx.Err() != nil {
		if e.builds[info.ID] == b {
			delete(e.builds, info.ID)
		}
		e.mu.Unlock()
		b.stop()
		return
	}
	delete(e.builds, info.ID)
	e.sessions[info.ID] = fresh
	chat := e.carried[info.ID]
	fresh.queue, fresh.queueConv = chat.queue, chat.conv
	fresh.asksSeen = chat.asksSeen
	delete(e.carried, info.ID)
	e.mu.Unlock()
	fresh.carry(chat.subs)
	if len(chat.queue) > 0 {
		time.AfterFunc(drainWait, fresh.checkCarriedQueue)
	}
	b.s = fresh
}

// dropBuildLocked ends the build of id, if it is of a start up to upTo (-1
// for any): it installs nothing. The caller holds e.mu.
func (e *Engine) dropBuildLocked(id string, upTo int) {
	if b := e.builds[id]; b != nil && (upTo < 0 || b.run <= upTo) {
		delete(e.builds, id)
		b.stop()
	}
}
