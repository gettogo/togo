package rpc

import (
	"encoding/json"
	"time"
)

const (
	methodGoalUpdated = "thread/goal/updated"
	methodGoalCleared = "thread/goal/cleared"
	// Captured Codex 0.167.0 replies led their goal snapshots by less
	// than 1 ms. Allow for scheduling and transport delay after a call.
	resumeEchoWindow = 250 * time.Millisecond
)

type deskThreads struct {
	byID map[string]*deskThread
	seq  uint64 // invalidates a pending move when another one supersedes it
	move *deskResume
}

type deskThread struct {
	started bool      // this connection saw the thread start
	goal    bool      // it had a goal at some point in this load
	working bool      // the session is still in a turn
	calls   int       // our outstanding resume calls on this connection
	echo    time.Time // don't act on a snapshot through this time
}

type deskResume struct {
	from, to string
	seq      uint64
}

// deskThread is called under t.mu. Unknown threads past the limit are
// ineligible for an inferred move.
func (t *threads) deskThread(id string) *deskThread {
	if t.desk.byID == nil {
		t.desk.byID = map[string]*deskThread{}
	}
	th := t.desk.byID[id]
	if th == nil && len(t.desk.byID) < 4096 {
		th = &deskThread{}
		t.desk.byID[id] = th
	}
	return th
}

func (t *threads) ownResume(id string) func(time.Time, bool) {
	t.mu.Lock()
	th := t.deskThread(id)
	if th == nil {
		t.mu.Unlock()
		return nil
	}
	th.calls++
	t.mu.Unlock()
	return func(at time.Time, answered bool) {
		t.mu.Lock()
		defer t.mu.Unlock()
		th.calls--
		th.echo = at.Add(resumeEchoWindow)
		if !answered {
			// A late response to an unanswered call cannot be correlated.
			th.started = false
		}
	}
}

// observeDesk handles the wire notifications in arrival order. On Codex
// 0.167.0 a resume on the TUI socket broadcasts a goal snapshot, even for
// a loaded thread. This is a side effect, not a focus event. Ignore our
// own snapshots and threads that have had a goal or whose start we did
// not see. If the hint is wrong, the next turn returns the chat to the
// thread on the terminal. The state is local to this feed connection.
func (t *threads) observeDesk(m Message, at time.Time) string {
	var p struct {
		ID     string `json:"threadId"`
		Thread struct {
			ID        string  `json:"id"`
			Parent    *string `json:"parentThreadId"`
			Ephemeral bool    `json:"ephemeral"`
		} `json:"thread"`
		Status struct {
			Type string `json:"type"`
		} `json:"status"`
	}
	switch m.Method {
	case "thread/started", "thread/closed", "thread/status/changed", "turn/started", "turn/completed", methodGoalUpdated, methodGoalCleared:
	default:
		return ""
	}
	if json.Unmarshal(m.Params, &p) != nil {
		return ""
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if m.Method == "thread/started" {
		if p.Thread.ID != "" && !p.Thread.Ephemeral && (p.Thread.Parent == nil || *p.Thread.Parent == "") {
			t.desk.seq++
			if th := t.deskThread(p.Thread.ID); th != nil {
				th.started = true
			}
		}
		return ""
	}
	if p.ID == "" {
		return ""
	}
	switch m.Method {
	case "thread/closed":
		delete(t.desk.byID, p.ID)
		if move := t.desk.move; move != nil && (p.ID == move.to || p.ID == move.from) {
			t.desk.seq++
		}
	case methodGoalUpdated:
		if th := t.deskThread(p.ID); th != nil {
			th.goal = true
		}
	case "thread/status/changed", "turn/started", "turn/completed":
		if th := t.desk.byID[p.ID]; th != nil {
			th.working = m.Method == "turn/started" || p.Status.Type == "active"
			if p.ID == t.cur && th.working {
				t.desk.seq++
			}
		}
	case methodGoalCleared:
		if t.canMoveDesk(p.ID) {
			th := t.desk.byID[p.ID]
			if th.calls == 0 && at.After(th.echo) {
				return p.ID
			}
		}
	}
	return ""
}

func (t *threads) claimDesk(id, followed string) *deskResume {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.desk.move != nil {
		// Neither hint is safe to apply once a second resume overlaps it.
		t.desk.seq++
		return nil
	}
	if followed == "" || t.cur != followed || !t.canMoveDesk(id) {
		return nil
	}
	t.desk.move = &deskResume{from: followed, to: id, seq: t.desk.seq}
	return t.desk.move
}

func (t *threads) takeDesk(move *deskResume, followed string, hasHistory bool) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if move != t.desk.move {
		return false
	}
	t.desk.move = nil
	if !hasHistory || move.seq != t.desk.seq || move.from != followed || followed != t.cur || !t.canMoveDesk(move.to) {
		return false
	}
	t.cur = move.to
	t.desk.seq++
	return true
}

func (t *threads) canMoveDesk(id string) bool {
	to, from := t.desk.byID[id], t.desk.byID[t.cur]
	return id != t.cur && t.top[id] && to != nil && to.started && !to.goal && from != nil && !from.working
}
