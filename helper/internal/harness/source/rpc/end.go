package rpc

import (
	"context"
	"encoding/json"

	"github.com/gettogo/togo/helper/internal/harness/source"
)

// ThreadEnd reads the last native turn of the selected Codex thread.
// thread/resume is a mutating attachment. Never use it as a probe.
func (r *Runner) ThreadEnd(ctx context.Context, endpoint, thread string) (source.Cursor, error) {
	c, err := r.fetchConn(ctx, endpoint)
	if err != nil {
		return source.Cursor{}, source.ErrNoEnd
	}
	raw, err := c.Call(ctx, "thread/read", map[string]any{"threadId": thread, "includeTurns": true})
	if err != nil {
		return source.Cursor{}, source.ErrNoEnd
	}
	var reply struct{ Thread threadHead }
	if json.Unmarshal(raw, &reply) != nil || reply.Thread.ID != thread || reply.Thread.Turns == nil {
		return source.Cursor{}, source.ErrNoEnd
	}
	if len(reply.Thread.Turns) == 0 {
		return source.Cursor{}, nil
	}
	turn := reply.Thread.Turns[len(reply.Thread.Turns)-1]
	if turn.ID == "" || turn.Items == nil || (turn.ItemsView != "" && turn.ItemsView != "full") {
		return source.Cursor{}, source.ErrNoEnd
	}
	mark := turn.cursor()
	if len(turn.Items) > 0 && mark.Item == "" {
		return source.Cursor{}, source.ErrNoEnd
	}
	return mark, nil
}

type threadHead struct {
	ID    string
	Turns []turnHead
}

type turnHead struct {
	ID, ItemsView string
	Items         []struct{ ID string }
}

func (t turnHead) cursor() source.Cursor {
	c := source.Cursor{Native: t.ID}
	if len(t.Items) > 0 {
		c.Item = t.Items[len(t.Items)-1].ID
	}
	return c
}
