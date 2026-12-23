package approval

import (
	"time"

	"github.com/gettogo/togo/helper/internal/panelock"
	"github.com/gettogo/togo/helper/internal/wire"
)

// EndStart lets go of what the store kept for a session whose start
// ended: its pending requests close as gone, the question waits of its
// hooks end, its marks and commands go.
// It runs while the registry of starts holds the id (starts.Registry), so
// it takes only s.mu, never the pane, and announces nothing: whoever holds
// the pane may be waiting, through the worker, on that id, and the hub may
// be busy delivering another event. It returns the announcement of the
// closes, which the caller makes once it let go of the id. An answer typed
// under the pane meanwhile finds its request closed before its next key.
func (s *Store) EndStart(sessionID string) (announce func()) {
	// Dropped when nobody holds or waits for it: the session is gone for
	// good, and its pane lock would otherwise stay for the life of the
	// daemon. Forget never waits.
	defer panelock.Forget(sessionID)
	s.mu.Lock()
	type closing struct {
		session *string
		request string
	}
	var closed []closing
	for cur := s.pendingForSession(sessionID); cur != nil; cur = s.pendingForSession(sessionID) {
		setClosedLocked(cur, wire.ResolutionGone)
		closed = append(closed, closing{cur.a.SessionID, cur.a.RequestID})
	}
	// The hooks of the ended start that wait on a question get no answer:
	// each wait is let go by its own handle, never a later one's.
	for qid, w := range s.questions {
		if w.session == sessionID {
			close(w.ch)
			delete(s.questions, qid)
		}
	}
	s.removeMarksLocked(sessionID, "", time.Time{})
	delete(s.commands, sessionID)
	delete(s.calls, sessionID)
	s.mu.Unlock()
	return func() {
		// Under s.mu, as closeLocked publishes: the publisher keeps the
		// store's file in step and expects it held.
		s.mu.Lock()
		defer s.mu.Unlock()
		for _, c := range closed {
			s.cfg.Pub.Publish(wire.EventApprovalClosed, c.session, wire.ApprovalClosedEvent{
				RequestID: c.request, Resolution: wire.ResolutionGone,
			})
		}
	}
}

// setClosedLocked marks e closed and lets its asker go. Callers hold s.mu
// and announce the close.
func setClosedLocked(e *entry, resolution string) {
	e.state = stateClosed
	e.resolution = resolution
	if e.ask != nil {
		close(e.ask)
		e.ask = nil
	}
}
