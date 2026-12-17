package daemon

import (
	"context"

	"github.com/gettogo/togo/helper/internal/session"
)

// restored follows session.restore, which began the new start: what was
// kept of the earlier one went then (ended). The session is published,
// and the watcher taps it now rather than at the next reconcile.
func (c *Components) restored(ctx context.Context, sess session.Session) session.Session {
	go c.Watch.Reconcile(context.WithoutCancel(ctx))
	return c.Hub.PublishSession(sess)
}

// ended lets go of what the daemon's own parts kept for the starts of a
// session id that ended (starts.Registry): asks waiting on a local
// connection, the last done notification and the reminders of its
// requests.
func (c *Components) ended(id string, _ int) {
	c.Local.Forget(id)
	c.dedupe.forget(id)
	c.Sender.Remind.CancelSession(id)
}
