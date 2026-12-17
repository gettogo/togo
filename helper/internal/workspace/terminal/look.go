package terminal

import (
	"context"
	"time"
)

// lookLimit bounds one look for a session's agent process: a tmux call
// and two kernel reads, which a busy machine may hold up.
const lookLimit = 2 * time.Second

// lookBackoff is when a process not found is looked for again, off the
// worker. After the last, the tick (Options.Tick) and the session's own
// events look. A variable for tests.
var lookBackoff = []time.Duration{500 * time.Millisecond, time.Second, 2 * time.Second, 4 * time.Second}

// reidentify looks the pane's process up again and follows it (settle).
// Worker only.
func (t *Terminal) reidentify(ctx context.Context, s *sessionState) {
	t.identify(ctx, s)
	t.settle(s)
}

// identify looks the session's agent process up, within lookLimit. A look
// that fails says nothing of the process: one known before stays known,
// and nothing is ended or renamed for it. While a look runs off the
// worker, that one answers. Worker only.
func (t *Terminal) identify(ctx context.Context, s *sessionState) {
	if t.opt.Incarnation == nil {
		s.incErr = "the agent's process is not looked up here"
		return
	}
	if !s.lookMu.TryLock() {
		return
	}
	look, cancel := context.WithTimeout(ctx, lookLimit)
	inc, err := t.opt.Incarnation(look, s.id)
	cancel()
	s.lookMu.Unlock()
	if !t.took(s, inc, err) && !s.inc.Known() && !s.looking && !s.backedOff && !s.ended && !s.removed {
		t.lookAgain(ctx, s)
	}
}

// took records what one look found and reports whether it found the
// process. A failed look may still have seen the pane's pid.
func (t *Terminal) took(s *sessionState, inc Incarnation, err error) bool {
	switch {
	case err == nil && inc.Known():
		s.inc, s.incErr, s.backedOff = inc, "", false
		return true
	case err != nil:
		s.incErr = "the agent's process could not be found"
	default:
		s.incErr = "the agent's process could not be identified"
	}
	s.pid = 0
	if inc.PID > 0 {
		s.pid = inc.PID
	}
	return false
}

// lookAgain looks for the session's process off the worker, after each
// of lookBackoff, until it is found, so other sessions are not held up.
// One look runs at a time for a session, and none once the worker stops.
// Worker only.
func (t *Terminal) lookAgain(ctx context.Context, s *sessionState) {
	s.looking = true
	id, began, mu := s.id, s.relaunches, &s.lookMu
	go func() {
		var inc Incarnation
		var err error
		found := false
		for _, d := range lookBackoff {
			select {
			case <-ctx.Done():
				return
			case <-time.After(d):
			}
			mu.Lock()
			look, cancel := context.WithTimeout(ctx, lookLimit)
			inc, err = t.opt.Incarnation(look, id)
			cancel()
			mu.Unlock()
			if found = err == nil && inc.Known(); found {
				break
			}
		}
		_ = t.ask(ctx, func() {
			s.looking = false
			if s.removed || s.ended {
				return
			}
			if s.relaunches != began {
				// The agent was started again meanwhile: what this found may
				// be the one before. Look for the new one.
				t.reidentify(ctx, s)
				s.dirty = true
				t.poke()
				return
			}
			if s.inc.Known() {
				return // found meanwhile by a look on the worker, as fresh
			}
			if !t.took(s, inc, err) {
				s.backedOff = true
			}
			t.settle(s)
			s.dirty = true
			t.poke()
		})
	}()
}

// relaunched follows an agent started again in its pane: the process the
// conversation was served by is no longer taken for granted. Until a
// look finds the new one, nothing is acted on (a binding without a known
// process is never complete) and it is looked for again soon; the one
// found is a new generation unless it is the same process. Worker only.
func (t *Terminal) relaunched(ctx context.Context, s *sessionState) {
	s.inc, s.backedOff = Incarnation{}, false
	s.relaunches++
	if c := t.convs[s.current]; c != nil {
		// What it ran and asked so far is the old process's.
		c.before = map[string]bool{}
		for n := range c.runs {
			c.before[n] = true
		}
		for n := range c.reqs {
			c.before[n] = true
		}
		t.recordedBefore(ctx, c) // also what this helper no longer keeps
		c.inc, c.dirty = Incarnation{}, true
	}
	t.reidentify(ctx, s)
}
