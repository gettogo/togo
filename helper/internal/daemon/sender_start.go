package daemon

import (
	"context"
	"sync"
)

// subscribePush has what sends pushes hear the hub, which repeats no event,
// before any session is served and can publish. The sender's Remind must be
// set.
func (c *Components) subscribePush() {
	c.Will.Subscribe()
	c.Sender.Subscribe()
}

// runSender starts sending. Run calls it before it waits for tmux: agents
// already served ask for the user meanwhile, and the sender's queue is short.
func (c *Components) runSender(ctx context.Context, wg *sync.WaitGroup) {
	wg.Go(func() { c.Sender.Run(ctx) })
}
