package codex

import (
	"bytes"
	"encoding/json"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/source"
)

// Codex reports a thread's plan (turn/plan/updated) and the files its
// turn changed (turn/diff/updated) only as notifications. The thread/resume
// a restarted helper joins with holds turns and items, and none of the
// recorded resume results (testdata/appserver-*.jsonl) carries either, so
// after a helper restart, or when the helper reconnects to a running Codex,
// nothing would draw them until Codex sent them again.
//
// The helper keeps the last plan and the last changed files it saw for the
// thread it follows under run/follow-<session>.codex-live.json (0600) and
// draws them again when it joins that thread. They belong to one thread: a
// notice of another thread replaces them, and they are shown only on the
// thread they were saved for.
//
// Set: by each plan and diff notice of the main thread. Cleared: when the
// desk starts or resumes another conversation (turnStarted, resumedAtDesk),
// when the connection to Codex closes (Codex exited or restarted), and with
// the session (source.RemoveFollows). A helper restart, a reconnect and the
// end of a turn keep it.
const keepName = "codex-live"

// maxKeptRows bounds what is saved and what is read back.
const maxKeptRows = 500

type keptPlan struct {
	Turn string           `json:"turn"`
	At   time.Time        `json:"at"`
	Body harness.PlanBody `json:"body"`
	Rows []harness.Row    `json:"rows"`
}

type kept struct {
	Thread  string        `json:"thread"`
	Plan    *keptPlan     `json:"plan,omitempty"`
	Changes []harness.Row `json:"changes,omitempty"`

	raw []byte // what was last written
}

// loadKept reads what an earlier helper saved; unreadable or oversized
// content is ignored.
func loadKept(env harness.Env) kept {
	var k kept
	raw := source.LoadFollowed(env, keepName)
	if raw == "" || json.Unmarshal([]byte(raw), &k) != nil || !threadID.MatchString(k.Thread) ||
		len(k.Changes) > maxKeptRows || (k.Plan != nil && len(k.Plan.Rows) > maxKeptRows) {
		return kept{}
	}
	return k
}

// keptFor returns the saved state for thread, starting it over when it
// was saved for another thread.
func (a *AppServer) keptFor(thread string) *kept {
	if a.kept.Thread != thread {
		a.kept = kept{Thread: thread}
	}
	return &a.kept
}

// saveKept writes the state when it changed since the last write.
func (a *AppServer) saveKept() {
	b, err := json.Marshal(a.kept)
	if err != nil || !threadID.MatchString(a.kept.Thread) || bytes.Equal(b, a.kept.raw) {
		return
	}
	a.kept.raw = b
	source.SaveFollowed(a.env, keepName, string(b))
}

// forgetKept drops the saved plan and changes, in memory and on disk.
func (a *AppServer) forgetKept() {
	a.kept = kept{}
	source.SaveFollowed(a.env, keepName, "")
}

// keepPlan remembers the plan just drawn for thread.
func (a *AppServer) keepPlan(thread string, k keptPlan) {
	if thread == "" || len(k.Rows) > maxKeptRows {
		return
	}
	a.keptFor(thread).Plan = &k
	a.saveKept()
}

// keepChanges remembers the changed files just drawn for thread.
func (a *AppServer) keepChanges(thread string, rows []harness.Row) {
	if thread == "" {
		return
	}
	if len(rows) > maxKeptRows {
		rows = rows[:maxKeptRows]
	}
	a.keptFor(thread).Changes = rows
	a.saveKept()
}

// forgetKeptUnless drops what was saved unless it is for thread.
func (a *AppServer) forgetKeptUnless(thread string) {
	if a.kept.Thread != thread {
		a.forgetKept()
	}
}

// withKept adds the saved plan and changes to what joining thread drew,
// when thread is the main one.
func (a *AppServer) withKept(thread string, items []harness.Item, ops []harness.Op) ([]harness.Item, []harness.Op) {
	if thread != a.main {
		return items, ops
	}
	keptItems, keptOps := a.restoreKept(thread)
	return append(items, keptItems...), append(ops, keptOps...)
}

// restoreKept draws the plan and the changed files saved for thread, when
// it is the one just joined. Drawing them again is harmless: the plan item
// is replaced by its id and each section by its rows, and a notice that
// comes later replaces both.
func (a *AppServer) restoreKept(thread string) ([]harness.Item, []harness.Op) {
	if a.kept.Thread != thread {
		return nil, nil
	}
	var items []harness.Item
	var ops []harness.Op
	if p := a.kept.Plan; p != nil {
		id := "plan-" + p.Turn
		a.planned[id] = p.At
		body := p.Body
		items = append(items, harness.Item{ID: id, TurnID: p.Turn, Kind: harness.KindPlan, At: p.At, Plan: &body})
		ops = append(ops, harness.Op{Op: harness.OpReplace, Section: harness.SectionPlan, Rows: p.Rows})
	}
	if len(a.kept.Changes) > 0 {
		ops = append(ops, harness.Op{Op: harness.OpReplace, Section: harness.SectionChanges, Rows: a.kept.Changes})
	}
	return items, ops
}
