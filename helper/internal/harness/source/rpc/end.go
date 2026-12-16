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
	if json.Unmarshal(raw, &reply) != nil || reply.Thread.ID != thread || len(reply.Thread.Turns) == 0 {
		return source.Cursor{}, source.ErrNoEnd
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

// MappedTurn reports only native progress on the main thread. A delta
// or a sibling's resume cannot move its item boundary.
func MappedTurn(raw []byte, conv string) source.Cursor {
	var msg struct {
		Method string
		Params struct {
			ThreadID, TurnID string
			Turn             turnHead
			Item             struct{ ID string }
			Result           struct{ Thread threadHead }
		}
	}
	if json.Unmarshal(raw, &msg) != nil {
		return source.Cursor{}
	}
	p := msg.Params
	if msg.Method == MethodResume {
		thread := p.Result.Thread
		if thread.ID == conv && len(thread.Turns) > 0 {
			return thread.Turns[len(thread.Turns)-1].cursor()
		}
	} else if p.ThreadID == conv {
		switch msg.Method {
		case "turn/started", "turn/completed":
			return p.Turn.cursor()
		case "item/started", "item/completed":
			return source.Cursor{Native: p.TurnID, Item: p.Item.ID}
		}
	}
	return source.Cursor{}
}
