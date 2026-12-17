package terminal

import (
	"context"
	"time"

	"github.com/gettogo/togo/helper/internal/session"
)

// A session removed from Togo can come back under its id: its tmux server
// died while the helper went on, and the person restored it, which starts
// a new tmux session with the same id (session.Service.Restore). What
// tells it from late word about the removed one is when its tmux session
// was created, which every session event carries: Restore stamps the new
// one with its own time, and nothing about the removed one can carry a
// later one. Events may come in any order; a late one of the removed
// session is older than the removal's bar wherever it arrives, and one of
// the restored session is later than it wherever it arrives. A batch the
// engine published carries no such time, so a batch alone never brings a
// session back.

// remove ends the session's conversations for good, unless a session
// created later comes back under its id. Worker only.
func (t *Terminal) remove(s *sessionState) {
	if !s.removed {
		s.removed = true
		s.removedBar = s.created
		if s.removedBar.IsZero() {
			// Never told when it was created: one created from this second
			// on came after the removal. Restore stamps whole seconds.
			s.removedBar = time.Now().Truncate(time.Second).Add(-time.Nanosecond)
		}
	}
	t.removeConvs(s.id)
}

// restored reports whether info is of a session created after the one
// removed under its id.
func (s *sessionState) restored(info session.Session) bool {
	return s.removed && !info.CreatedAt.IsZero() && info.CreatedAt.After(s.removedBar)
}

// older reports whether info is of a session created before the one known
// under its id: late word about one that was removed and restored since.
func (s *sessionState) older(info session.Session) bool {
	return !info.CreatedAt.IsZero() && info.CreatedAt.Before(s.created)
}

func later(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}

// revive takes up a restored session in place of the removed one. Nothing
// of the old process carries over: a look for the new one starts afresh,
// and a look still running for the old one answers for nothing (its state
// stays removed). The session's conversations stay ended until its new
// chat shows one: resumed, the same one goes on, held until a look names
// the new process after its past was read again; that is a new
// generation, so the store ends the old one's turn and requests and
// withdraws what was queued for it, and everything recorded of it counts
// as the old one's, also a turn the feed sends again. A fresh chat is a
// conversation of its own, also one the agent has not named yet. Worker
// only.
func (t *Terminal) revive(ctx context.Context, old *sessionState) *sessionState {
	// What the record had online was taken in when it was first seen; the
	// removal settled it.
	s := &sessionState{id: old.id, names: map[string]string{}, listed: true, recordKnown: true, left: true,
		revivedAt: time.Now()}
	t.sessions[s.id] = s
	for _, c := range t.convs {
		if c.session != s.id {
			continue
		}
		s.namedFirst = true
		c.before = map[string]bool{}
		for n := range c.runs {
			c.before[n] = true
		}
		for n := range c.reqs {
			c.before[n] = true
		}
		t.recordedBefore(ctx, c)
		c.inc, c.revived, c.readBack, c.historyOnly = Incarnation{}, true, false, false
		c.pid, c.pidMoved, c.shownAt = 0, false, time.Time{}
	}
	return s
}

// settleRevived names the process of a restored session's conversation
// once its past is read again. Worker only.
func (t *Terminal) settleRevived(s *sessionState) {
	if c := t.convs[s.current]; c != nil && c.revived && !s.removed && t.pastRead(s) {
		t.settle(s)
	}
}

// pastRead reports whether a restored session's new process read its
// past again: what it publishes then is its own. The chat may be shown
// before (from what the session waits on), so being shown says nothing.
// A process that sends nothing for a tick is taken to have no past to
// read; one still reading it is waited for.
func (t *Terminal) pastRead(s *sessionState) bool {
	return s.revivedAt.IsZero() || !s.restoring && (s.pastRead || time.Since(s.revivedAt) >= t.opt.Tick)
}
