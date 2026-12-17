package daemon

import (
	"context"
	"time"

	"github.com/gettogo/togo/helper/internal/session"
	"github.com/gettogo/togo/helper/internal/wire"
)

// restored follows session.restore: whatever the hub kept about the
// session's previous run is cleared, the session is published, and the
// watcher taps it now rather than at the next reconcile.
func (c *Components) restored(ctx context.Context, sess session.Session) session.Session {
	c.Hub.ClearExit(sess.ID)
	c.Watch.Expect(sess.ID, sess.Run) // announced removed even if it dies unseen
	// Published before the tap reports anything of it: the hub lets go of
	// the earlier start first (hub/runs.go), which must not take the new
	// start's status with it.
	sess = c.Hub.PublishSession(sess)
	go c.Watch.Reconcile(context.WithoutCancel(ctx))
	return sess
}

// went lets go of what was kept for a start of a session that went: the
// watcher's removal, or the one the hub publishes when a restore's later
// start comes first (hub/runs.go). Requests the earlier start left open
// end; asks end with their own connection. The approval store publishes
// through the hub, so it is not called from inside the hub's consumer.
func (c *Components) went(ev wire.Event) {
	if ev.SessionID == nil || ev.Kind != wire.EventSessionRemoved {
		return
	}
	c.Local.Forget(*ev.SessionID)
	go c.Approvals.AgentExited(context.Background(), *ev.SessionID, time.Now())
}
