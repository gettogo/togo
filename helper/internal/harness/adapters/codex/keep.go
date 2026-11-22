package codex

import (
	"bytes"
	"encoding/json"
	"sync"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/source"
)

// Codex reports a thread's plan (turn/plan/updated) only as a
// notification. The thread/resume a restarted helper joins with holds turns
// and items, and none of the recorded resume results
// (testdata/appserver-*.jsonl) carries a plan, so after a helper restart, or
// when the helper joins a running Codex late, nothing would draw it until
// Codex sent it again.
//
// The helper keeps the last plan it saw for the thread it follows under
// run/follow-<session>.codex-live.json (0600) and draws it again when it
// joins that thread. The changed files are not kept: the engine reads them
// from git (engine/builtin.go refreshChanges) at start and every 30 s, and
// a saved copy would replace git's rows and keep line counts that no longer
// hold.
//
// A saved plan is drawn only when the thread is the one saved for and no
// turn of the thread started after the plan was saved: Codex worked while
// the helper was down, and its steps are no longer the current ones.
//
// Set: by each plan notice of the main thread (never before the main thread
// is known, so a subagent's notice cannot replace it). Cleared: when the
// desk starts or resumes another conversation (turnStarted, resumedAtDesk),
// when a resume shows a later turn, and with the session
// (source.RemoveFollows). A helper restart, a reconnect, the end of a turn
// and a close of the connection keep it. The write happens off the
// caller's goroutine, in order, the last one wins.
const keepName = "codex-live"

// Bounds on what is saved and read back.
const (
	maxKeptRows = 500
	maxKeptID   = 128
)

type keptPlan struct {
	Turn  string           `json:"turn"`
	At    time.Time        `json:"at"`    // when the plan first showed
	Saved time.Time        `json:"saved"` // its last update
	Body  harness.PlanBody `json:"body"`
	Rows  []harness.Row    `json:"rows"`
}

type kept struct {
	Thread string    `json:"thread"`
	Plan   *keptPlan `json:"plan,omitempty"`

	raw []byte // what was last handed to the writer
	out *keepWriter
}

// keepWriter writes the saved state off the session's lock: put hands it
// the newest value and returns; one goroutine, running only while there
// is something to write, writes values in order and skips superseded ones.
type keepWriter struct {
	mu      sync.Mutex
	pending *string
	running bool
}

func (w *keepWriter) put(env harness.Env, value string) {
	w.mu.Lock()
	w.pending = &value
	if w.running {
		w.mu.Unlock()
		return
	}
	w.running = true
	w.mu.Unlock()
	go func() {
		for {
			w.mu.Lock()
			v := w.pending
			w.pending = nil
			if v == nil {
				w.running = false
				w.mu.Unlock()
				return
			}
			w.mu.Unlock()
			source.SaveFollowed(env, keepName, *v)
		}
	}()
}

// loadKept reads what an earlier helper saved; unreadable or oversized
// content is ignored, and text is clipped as a notice's is.
func loadKept(env harness.Env) kept {
	k := kept{out: &keepWriter{}}
	raw := source.LoadFollowed(env, keepName)
	var got kept
	if raw == "" || json.Unmarshal([]byte(raw), &got) != nil || !threadID.MatchString(got.Thread) {
		return k
	}
	if p := got.Plan; p != nil {
		if len(p.Rows) > maxKeptRows || len(p.Turn) > maxKeptID {
			return k
		}
		for i := range p.Rows {
			p.Rows[i].Title = truncate(p.Rows[i].Title, harness.MaxTitle)
		}
		p.Body.Current = truncate(p.Body.Current, harness.MaxTitle)
	}
	k.Thread, k.Plan = got.Thread, got.Plan
	return k
}

// save hands the state to the writer when it changed.
func (a *AppServer) saveKept() {
	b, err := json.Marshal(a.kept)
	if err != nil || !threadID.MatchString(a.kept.Thread) || bytes.Equal(b, a.kept.raw) {
		return
	}
	a.kept.raw = b
	a.kept.out.put(a.env, string(b))
}

// forgetKept drops the saved plan, in memory and on disk.
func (a *AppServer) forgetKept() {
	a.kept.Thread, a.kept.Plan, a.kept.raw = "", nil, nil
	a.kept.out.put(a.env, "")
}

// forgetKeptUnless drops what was saved unless it is for thread.
func (a *AppServer) forgetKeptUnless(thread string) {
	if a.kept.Thread != thread {
		a.forgetKept()
	}
}

// planNotice draws a plan notice and keeps the plan it drew, when it is
// the main thread's.
func (a *AppServer) planNotice(params json.RawMessage, at time.Time) ([]harness.Item, []harness.Op) {
	items, ops := a.plan(params, at)
	var p struct {
		ThreadID string `json:"threadId"`
	}
	if len(items) != 1 || len(ops) != 1 || items[0].Plan == nil || a.main == "" ||
		json.Unmarshal(params, &p) != nil || p.ThreadID != a.main || len(ops[0].Rows) > maxKeptRows {
		return items, ops
	}
	if a.kept.Thread != a.main {
		a.kept.Thread = a.main
	}
	a.kept.Plan = &keptPlan{Turn: items[0].TurnID, At: items[0].At, Saved: at, Body: *items[0].Plan, Rows: ops[0].Rows}
	a.saveKept()
	return items, ops
}

// withKept adds the saved plan to what joining thread drew, when thread is
// the main one and the saved plan is still current for the turns it holds.
func (a *AppServer) withKept(thread string, turns []turnPayload, items []harness.Item, ops []harness.Op) ([]harness.Item, []harness.Op) {
	p := a.kept.Plan
	if thread != a.main || a.kept.Thread != thread || p == nil {
		return items, ops
	}
	for _, t := range turns {
		if t.ID != p.Turn && secs(t.StartedAt).After(p.Saved) {
			a.forgetKept()
			return items, ops
		}
	}
	id := "plan-" + p.Turn
	a.planned[id] = p.At
	body := p.Body
	items = append(items, harness.Item{ID: id, TurnID: p.Turn, Kind: harness.KindPlan, At: p.At, Plan: &body})
	return items, append(ops, harness.Op{Op: harness.OpReplace, Section: harness.SectionPlan, Rows: p.Rows})
}
