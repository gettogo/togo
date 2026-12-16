package daemon

import (
	"context"

	"github.com/gettogo/togo/helper/internal/workspace/dispatch"
	"github.com/gettogo/togo/helper/internal/workspace/store"
	"github.com/gettogo/togo/helper/internal/workspace/terminal"
)

// Deliver starts a writer for each supported live conversation.
func (c *Components) Deliver(ctx context.Context, db *store.Store, t *terminal.Terminal) *dispatch.Service {
	sessions := c.API.Sessions
	sessions.EnablePiLaunchFiles()
	svc := dispatch.Start(ctx, db, c.Harness, dispatch.TerminalBinder{QueueTokens: sessions.Tmux, Terminal: t, ServeFirst: c.ServeFirst}, t)
	// Answers go through the approval store as version 1's do.
	svc.SetAnswers(c.Approvals, nil)
	return svc
}
