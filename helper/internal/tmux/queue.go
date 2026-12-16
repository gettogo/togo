package tmux

import (
	"context"
	"crypto/rand"
	"errors"
	"strings"
)

// The session stamp survives a helper crash. The server stamp changes
// when the whole helper starts in legacy mode, even if the workspace
// directory is gone. Neither stamp grants access to the agent.
const (
	queueStamp  = "@togo_queue"
	legacyStamp = "@togo_legacy"
)

// QueueToken is called with exclusive ownership of this session's input.
func (c *Client) QueueToken(ctx context.Context, session string) (string, error) {
	out, err := c.run(ctx, "display-message", "-p", "-t", "="+session+":", "#{"+legacyStamp+"}:#{"+queueStamp+"}")
	if err != nil {
		return "", err
	}
	legacy, token, ok := strings.Cut(strings.TrimSpace(out), ":")
	if !ok {
		return "", errors.New("tmux: missing queue stamp")
	}
	if token == "" {
		token = rand.Text()
		if err := c.SetOption(ctx, session, queueStamp, token); err != nil {
			return "", err
		}
	}
	return legacy + ":" + token, nil
}

// RetireQueue breaks continuity for just the session returning to the
// version 1 writer. A vanished session has lost its stamp already.
func (c *Client) RetireQueue(ctx context.Context, session string) error {
	err := c.UnsetOption(ctx, session, queueStamp)
	if errors.Is(err, ErrNoSession) {
		return nil
	}
	return err
}

// RetireQueues covers an intervening daemon that cannot open storage
// or has the workspace switched off. It never starts a server.
func (c *Client) RetireQueues(ctx context.Context) error {
	return c.SetServerOption(ctx, legacyStamp, rand.Text())
}
