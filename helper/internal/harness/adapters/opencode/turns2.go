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
	open := e.turnOf[d.SessionID]
	if e.lost && d.SessionID == e.main {
		e.lost = false
		// A session read may already have closed the old turn after
		// the stream put a new prompt in it.
		if e.turns[open] != nil || e.lostPrompt.ID != "" {
			return e.startedAfterLoss(evID, d, at)
		}
	}
	if e.turns[open] != nil {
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

// startedAfterLoss opens the turn of an execution that starts while an earlier
// turn still looks open because the stream was down at its end: a session runs
// one execution at a time, so the earlier one is over. The prompt that came
// before the start was put in that turn, as one typed into a running turn is;
// it is the new turn's.
func (e *Events2) startedAfterLoss(evID string, d ev2, at time.Time) ([]harness.Item, []harness.Op) {
	prompt := e.lostPrompt
	e.lostPrompt = harness.Item{}
	var items []harness.Item
	var ops []harness.Op
	if e.turnOf[d.SessionID] != "" {
		// Its result is unknown. Only an observed success can say that
		// an earlier retry recovered.
		items, ops = e.ended(d.SessionID, harness.StateIdle, at)
	}
	if prompt.ID != "" {
		e.inbox[d.SessionID] = "turn-" + prompt.ID
	}
	next, more := e.started(evID, d, at)
	if prompt.ID != "" {
		prompt.TurnID = e.turnOf[d.SessionID]
		next = append(next, prompt)
	}
	return append(items, next...), append(ops, more...)
}

// running notes a step, text or tool update of a turn that is still going:
// after a reconnect it is the first sign the turn kept running while the
// stream was down, so the session is working again.
func (e *Events2) running(sess string) {
	if e.lost && sess == e.main {
		e.state["working"], e.state["idle"] = "true", "false"
		e.lost, e.lostPrompt = false, harness.Item{}
		e.begun.turn() // its start may have gone by with the stream
	}
}
