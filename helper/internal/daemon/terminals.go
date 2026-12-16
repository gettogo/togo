package daemon

import (
	"context"
	"errors"

	"github.com/gettogo/togo/helper/internal/harness/procs"
	"github.com/gettogo/togo/helper/internal/session"
	"github.com/gettogo/togo/helper/internal/wire"
	"github.com/gettogo/togo/helper/internal/workspace/dispatch"
	"github.com/gettogo/togo/helper/internal/workspace/terminal"
)

// WatchTerminals makes every session the engine serves a conversation in
// the workspace store, once one is attached. It only reads: the engine,
// the hub and the approval store are watched, never driven. Call it
// before Start, so no session publishes before it watches.
func (c *Components) WatchTerminals() *terminal.Terminal {
	svc := c.API.Sessions
	t := terminal.New(terminal.Options{
		Describe:          c.Harness.Describe,
		RequireWriter:     dispatch.RequiresWriter,
		OpenCodeLaunchEnd: c.Harness.OpenCodeLaunchEnd,
		PiLaunchFile:      svc.PiLaunchFile,
		PiLaunchEnd:       c.Harness.PiLaunchEnd,
		SourceEnd:         func(ctx context.Context, id string) error { _, err := c.Harness.SourceEnd(ctx, id); return err },
		Resolve:           func(ctx context.Context, id string) (session.Session, error) { return svc.Resolve(ctx, id) },
		Incarnation: func(ctx context.Context, id string) (terminal.Incarnation, error) {
			p, err := svc.Tmux.AgentPane(ctx, id)
			if err != nil {
				return terminal.Incarnation{}, err
			}
			if p.PID <= 0 {
				return terminal.Incarnation{}, errors.New("no agent process in the pane")
			}
			started, err := procs.Started(p.PID)
			return terminal.Incarnation{PID: p.PID, Started: started}, err
		},
		Approval: func(sessionID, requestID string) (wire.Approval, bool) {
			for _, a := range c.Approvals.Pending(sessionID) {
				if a.RequestID == requestID {
					return a, true
				}
			}
			return wire.Approval{}, false
		},
		Pending: func(id string) ([]wire.Approval, bool) { return c.Approvals.Pending(id), true },
		Sessions: func(ctx context.Context) ([]string, error) {
			list, err := svc.List(ctx)
			var ids []string
			for _, s := range list {
				if s.Managed {
					ids = append(ids, s.ID)
				}
			}
			return ids, err
		},
		Waiting: c.Harness.Waiting,
		Logf:    c.logf,
	})
	c.Harness.SetObserver(t)
	c.Hub.OnEvent(t.Observe)
	// Each start is bounded by the engine's own wait (Delivered).
	c.stopServing = c.serveAll(c.Harness.Delivered)
	return t
}

// StopWatchingTerminals undoes WatchTerminals: the engine stops copying
// what it publishes and the watcher ends.
func (c *Components) StopWatchingTerminals(t *terminal.Terminal) {
	if c.stopServing != nil {
		c.stopServing()
		c.stopServing = nil
	}
	c.Harness.SetObserver(nil)
	t.Close()
}
