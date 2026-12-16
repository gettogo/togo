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
	return dispatch.Start(ctx, db, c.Harness, dispatch.TerminalBinder{QueueTokens: sessions.Tmux, Terminal: t, ServeFirst: c.ServeFirst}, t)
}
