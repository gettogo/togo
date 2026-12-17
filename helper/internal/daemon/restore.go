package daemon

import (
	"context"
	"encoding/json"

	"github.com/gettogo/togo/helper/internal/rpc"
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
// connection, the last done notification, the reminders of its requests
// and the requests, commands and pane lock the approval store kept. It is
// the mark of the end, all under locks held for memory only; the closes
// of the requests are announced afterwards, as publishing waits for the
// hub.
func (c *Components) ended(id string, _ int) {
	c.Local.Forget(id)
	c.Local.TurnStarted(id) // forgets its last done
	c.Sender.Remind.CancelSession(id)
	announce := c.Approvals.EndStart(id)
	go announce()
}

// killed forgets the starts of a session the person removed, once the
// watcher announced its end: it does not come back.
func (c *Components) killed(params json.RawMessage) {
	var k struct {
		ID string `json:"id"`
	}
	if json.Unmarshal(params, &k) == nil {
		c.Starts.Forget(k.ID)
	}
}

// answer publishes the session a built-in method changed and answers with
// it. session.create answers with what it made, also when that start
// ended already; a rename is answered only for the start that is current.
func (c *Components) answer(method string, sess session.Session) (any, *rpc.Error) {
	if method == "session.create" {
		return c.Hub.PublishSession(sess), nil
	}
	renamed, err := c.Hub.PublishCurrent(sess)
	if err != nil {
		return nil, rpc.NewError(rpc.CodeNotFound, nil)
	}
	return renamed, nil
}
