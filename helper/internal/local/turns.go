package local

import (
	"context"

	"github.com/gettogo/togo/helper/internal/wire"
)

// closeAgentPrompts closes the session's pending prompt approvals as
// answered at the desk: the agent moved on, so the user answered there.
// Asks are left alone; they belong to scripts, not the agent.
func (h *Handlers) closeAgentPrompts(id string) {
	if h.Approvals == nil {
		return
	}
	for _, a := range h.Approvals.Pending(id) {
		if a.Source != wire.SourceAsk {
			h.Approvals.CloseDesk(a.RequestID)
		}
	}
}

// closeAnsweredPrompts runs when a tool finished. Another tool of the same
// turn may still be waiting at its permission prompt, so a store that can
// read the screen keeps an approval whose prompt is still shown.
func (h *Handlers) closeAnsweredPrompts(ctx context.Context, id string) {
	if c, ok := h.Approvals.(interface {
		CloseAnswered(ctx context.Context, sessionID string)
	}); ok {
		c.CloseAnswered(ctx, id)
		return
	}
	h.closeAgentPrompts(id)
}

// setTurn records whether id has a turn under way and returns whether it
// had one.
func (h *Handlers) setTurn(id string, open bool) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.turns == nil {
		h.turns = map[string]bool{}
	}
	was := h.turns[id]
	if open {
		h.turns[id] = true
	} else {
		delete(h.turns, id)
	}
	return was
}

// Forget drops what the handlers keep for a session whose start ended,
// so nothing of it grows for the life of the daemon or reaches a later
// start: its turn, the asks its hooks named with their doubts and untied
// time, as askDone does when a call ends. It takes h.mu only.
func (h *Handlers) Forget(id string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.meta, id)
	delete(h.turns, id)
	delete(h.asking, id)
	delete(h.asks, id)
	delete(h.doubt, id)
	delete(h.untiedUntil, id)
	delete(h.named, id)
	if t := h.doneT[id]; t != nil {
		t.Stop()
		delete(h.doneT, id)
	}
}
