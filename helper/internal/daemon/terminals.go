package daemon

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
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
	var turns sync.Map // the sessions serveAll came to, by id
	starts := terminal.NewStarts("")
	if c.Push != nil && c.Push.Home != "" {
		starts = terminal.NewStarts(filepath.Join(c.Push.Home, "run", "agent-starts.json"))
	}
	t := terminal.New(terminal.Options{
		Starts:         c.Starts,
		ProjectChanged: c.Hub.SetProject,
		// Describing a session would serve it: one still waiting for its
		// first turn to be read (serveAll) is not described, and offers
		// nothing yet. One that had its turn is: the engine lets a session
		// go when its agent is relaunched, and this serves it again.
		Describe: func(ctx context.Context, id string) (harness.Descriptor, error) {
			if _, had := turns.Load(id); !had && !c.Harness.Serving(id) {
				return harness.Descriptor{}, errNotServed
			}
			return c.Harness.Describe(ctx, id)
		},
		WorkspaceAction:   dispatch.Serves,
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
			// The birth names the process; its wall start moves when the
			// clock is set, so the one kept for the birth is given.
			birth, err := procs.Birth(p.PID)
			if err != nil {
				// The pane's pid alone, seen: another one later is another
				// process.
				return terminal.Incarnation{PID: p.PID}, err
			}
			started, err := procs.Started(p.PID)
			return starts.Of(terminal.Incarnation{PID: p.PID, Started: started, Birth: birth}), err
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
		Ended: func(id string) (string, string) {
			e, _ := c.Approvals.Ended(id)
			return e.Decision, e.Choice
		},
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
	c.stopServing = c.serveAll(c.API.Sessions.List, func(runCtx context.Context, id string) {
		ctx, cancel := context.WithTimeout(runCtx, serveReadWait)
		defer cancel()
		turns.Store(id, true)
		c.Harness.ServeRead(ctx, id)
		awaitWritten(ctx, t.Backlog, id)
	})
	return t
}

// ReadFirst has the engine read the history of the conversation a client
// reads before the others still waiting. It never waits for that.
func (c *Components) ReadFirst(t *terminal.Terminal, conversationID string) {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if id, ok := t.SessionOf(ctx, conversationID); ok {
			c.ServeFirst(id)
		}
	}()
}

var errNotServed = errors.New("the session is not served yet")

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
