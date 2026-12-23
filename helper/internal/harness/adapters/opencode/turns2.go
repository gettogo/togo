package opencode

import (
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
)

// started opens a turn, named after the prompt that started it (an item
// id of its own: "turn-" and the prompt's).
func (e *Events2) started(evID string, d ev2, at time.Time) ([]harness.Item, []harness.Op) {
	if !e.follows(d.SessionID) {
		if e.main != "" || d.SessionID == "" || e.kids.has(d.SessionID) {
			return nil, nil
		}
		e.setMain(d.SessionID)
	}
	if id := e.turnOf[d.SessionID]; id != "" && e.turns[id] != nil {
		// A turn read from the past is running: this start is its own, seen
		// again (a restart in the middle of it). It is that turn, not a second.
		delete(e.inbox, d.SessionID)
		return nil, nil
	}
	id := e.inbox[d.SessionID]
	delete(e.inbox, d.SessionID)
	if id == "" {
		id = "turn-" + evID
	}
	tu := &turn{session: d.SessionID, started: at, state: harness.StateRunning, steps: map[string]bool{}, files: map[string]bool{}}
	e.turns[id] = tu
	e.turnOf[d.SessionID] = id
	if d.SessionID == e.main {
		e.state["turn"] = id
		e.state["working"], e.state["idle"] = "true", "false"
		e.begun.turn()
	}
	return []harness.Item{e.turnItem(id, tu, nil)}, nil
}
