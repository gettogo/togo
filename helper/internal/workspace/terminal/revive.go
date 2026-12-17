package terminal

import (
	"context"
	"time"

	"github.com/gettogo/togo/helper/internal/session"
)

// A session removed from Togo can come back under its id: its tmux server
// died while the helper went on, and the person restored it, which starts
// a new tmux session with the same id (session.Service.Restore). What
// tells the two apart is the count of starts of the id (session.Session.
// Run): Restore raises it before tmux starts, the session events of the
// new session carry the higher count and a removal names the count it is
// about. A session event revives the id only with a count above the
// removed one's; one of the removed session, and a removal of an earlier
// start than is known, are late word wherever they arrive. A batch the
// engine published carries no count, so a batch alone never revives.

// remove ends the session's conversations for good, unless a later start
// of its id comes back. A removal of an earlier start than the one known
// is late word: the restored session stays. Worker only.
func (t *Terminal) remove(s *sessionState, run int) {
	if run < s.run {
		return
	}
	s.removed, s.removedRun = true, max(s.removedRun, run, s.run)
	t.removeConvs(s.id)
}

// restored reports whether info is a later start of the id than the one
// removed.
func (s *sessionState) restored(info session.Session) bool {
	return s.removed && info.Run > s.removedRun
}

// older reports whether info is of an earlier start of the id than the
// one known: late word about one that was removed and restored since.
func (s *sessionState) older(info session.Session) bool {
	return info.Run < s.run
}

// revive takes up a restored session in place of the removed one. Nothing
// of the old process carries over: a look for the new one starts afresh,
// and a look still running for the old one answers for nothing (its state
// stays removed). The session's conversations stay ended until its new
// chat shows one. Resumed, the same one goes on under a new generation
// once a look names the new process, so the store ends the old one's turn
// and requests and withdraws what was queued for it. Every run and
// request it had before, here or in the store, is fenced for good (fence.go):
// the new process's feed reads them again as it reads its past, at any
// time, and they are never taken for its own. A fresh chat is a conversation of
// its own, also one the agent has not named yet. Worker only.
func (t *Terminal) revive(ctx context.Context, old *sessionState) *sessionState {
	// What the record had online was taken in when it was first seen; the
	// removal settled it.
	s := &sessionState{id: old.id, names: map[string]string{}, listed: true, recordKnown: true, left: true}
	t.sessions[s.id] = s
	for _, c := range t.convs {
		if c.session != s.id {
			continue
		}
		s.namedFirst = true
		c.fence = c.fence.with(c)
		c.fenceRead = false
		t.readFence(ctx, c)
		c.inc, c.revived, c.readBack, c.historyOnly = Incarnation{}, true, false, false
		c.pid, c.pidMoved, c.shownAt = 0, false, time.Time{}
	}
	return s
}

// settleRevived names the process of a restored session's conversation
// once its fence is read. Worker only.
func (t *Terminal) settleRevived(ctx context.Context, s *sessionState) {
	c := t.convs[s.current]
	if c == nil || !c.revived || s.removed {
		return
	}
	t.readFence(ctx, c)
	t.settle(s)
}
