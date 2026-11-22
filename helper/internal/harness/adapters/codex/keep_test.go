package codex

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/source"
)

// The recorded turn's plan and diff notices (appserver-turn.jsonl:21, 22).
func noticeRecords(t *testing.T) (plan, diff harness.Record) {
	t.Helper()
	for _, r := range records(t, "appserver-turn.jsonl") {
		switch {
		case strings.Contains(string(r.Data), `"turn/plan/updated"`):
			plan = r
		case strings.Contains(string(r.Data), `"turn/diff/updated"`):
			diff = r
		}
	}
	if plan.Data == nil || diff.Data == nil {
		t.Fatal("no plan or diff notice in the recording")
	}
	return plan, diff
}

func keptEnv(t *testing.T) harness.Env {
	return harness.Env{SessionID: "s_codexkeep1", Vars: map[string]string{source.VarTogoHome: t.TempDir()}}
}

func sectionOf(ops []harness.Op, section string) (harness.Op, bool) {
	for _, op := range ops {
		if op.Section == section {
			return op, true
		}
	}
	return harness.Op{}, false
}

// A helper that joins the thread again, after a restart or late, draws the
// plan and the changed files it saw, once, whatever order the records come.
func TestRestartDrawsThePlanAndChangesAgain(t *testing.T) {
	env := keptEnv(t)
	plan, diff := noticeRecords(t)
	m := NewAppServer(env)
	m.Map(resumeOf(t, threadA, 1794000000))
	m.Map(plan)
	m.Map(diff)

	after := NewAppServer(env)
	items, ops := after.Map(resumeOf(t, threadA, 1794000000))
	p, ok := sectionOf(ops, harness.SectionPlan)
	if !ok || len(p.Rows) != 3 || p.Rows[1].State != harness.RowActive {
		t.Fatalf("plan after the restart: %+v", p)
	}
	c, ok := sectionOf(ops, harness.SectionChanges)
	if !ok || len(c.Rows) != 2 || c.Rows[0].Title != "add.go" || c.Rows[0].Subtitle != "+1 -1" {
		t.Fatalf("changes after the restart: %+v", c)
	}
	var card *harness.PlanBody
	for _, it := range items {
		if it.Kind == harness.KindPlan {
			card = it.Plan
		}
	}
	if card == nil || card.Total != 3 || card.Done != 1 || card.Current != "Fix Add" {
		t.Fatalf("plan item after the restart: %+v", card)
	}
	// Joined again (a reconnect) or told again by Codex: the same rows.
	_, again := after.Map(resumeOf(t, threadA, 1794000000))
	if p2, _ := sectionOf(again, harness.SectionPlan); len(p2.Rows) != 3 {
		t.Fatalf("plan after a second join: %+v", p2)
	}
	_, live := after.Map(plan)
	if p3, _ := sectionOf(live, harness.SectionPlan); len(p3.Rows) != 3 {
		t.Fatalf("plan after the notice: %+v", p3)
	}
}

// What was kept belongs to its thread: another conversation joined by the
// helper shows none of it, and what a desk /new or a close removes does not
// come back with the next restart.
func TestKeptPlanBelongsToItsConversation(t *testing.T) {
	env := keptEnv(t)
	plan, diff := noticeRecords(t)
	m := NewAppServer(env)
	m.Map(resumeOf(t, threadA, 1794000000))
	m.Map(plan)
	m.Map(diff)

	other := NewAppServer(env)
	_, ops := other.Map(resumeOf(t, threadB, 1794000100))
	_, hasPlan := sectionOf(ops, harness.SectionPlan)
	_, hasChanges := sectionOf(ops, harness.SectionChanges)
	if hasPlan || hasChanges {
		t.Fatalf("another conversation drew the plan or changes: %+v", ops)
	}

	// The desk resumes another conversation: the server loaded it after
	// the helper first asked.
	m.Map(lateOf(t, resumeOf(t, threadB, 1794000100)))
	if got := NewAppServer(env); got.kept.Thread != "" {
		t.Fatalf("kept %q after the desk moved to another conversation", got.kept.Thread)
	}
}

// The desk's turn on a thread the server still had loaded moves the chat
// too.
func TestKeptPlanGoesWhenTheDeskStartsATurnElsewhere(t *testing.T) {
	env := keptEnv(t)
	plan, _ := noticeRecords(t)
	m := NewAppServer(env)
	m.Map(resumeOf(t, threadB, 1794000000))
	m.Map(resumeOf(t, threadA, 1794000100)) // fresher: the main thread
	m.Map(plan)
	started := `{"method": "turn/started", "params": {"threadId": "` + threadB + `", "turn": {"id": "019a0000-0000-7000-8000-0000000000f1", "items": [], "status": "inProgress", "startedAt": 1794009000}}}`
	m.Map(harness.Record{At: t0, Data: []byte(started)})
	if got := m.State()["harness_session"]; got != threadB {
		t.Fatalf("main thread %q, want %q", got, threadB)
	}
	if got := NewAppServer(env); got.kept.Thread != "" {
		t.Fatalf("kept %q after the desk moved to another conversation", got.kept.Thread)
	}
}

func TestKeptPlanGoesWhenCodexCloses(t *testing.T) {
	env := keptEnv(t)
	plan, _ := noticeRecords(t)
	m := NewAppServer(env)
	m.Map(resumeOf(t, threadA, 1794000000))
	m.Map(plan)
	m.Map(harness.Record{At: t0, Data: []byte(`{"method":"rpc/closed"}`)})
	_, ops := NewAppServer(env).Map(resumeOf(t, threadA, 1794000000))
	if _, ok := sectionOf(ops, harness.SectionPlan); ok {
		t.Fatal("the plan of a Codex that exited was drawn again")
	}
}

func TestKeptPlanIgnoresDamagedFile(t *testing.T) {
	env := keptEnv(t)
	run := filepath.Join(env.Vars[source.VarTogoHome], "run")
	if err := os.MkdirAll(run, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, body := range []string{`{"id":"not json"}`, `{"id":"{\"thread\":\"zz\"}"}`, `{`} {
		if err := os.WriteFile(filepath.Join(run, "follow-"+env.SessionID+".codex-live.json"), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if k := NewAppServer(env).kept; k.Thread != "" {
			t.Fatalf("read %+v from %s", k, body)
		}
	}
}

func TestKeptPlanFileIsPrivateAndRemovedWithTheSession(t *testing.T) {
	env := keptEnv(t)
	plan, _ := noticeRecords(t)
	m := NewAppServer(env)
	m.Map(resumeOf(t, threadA, 1794000000))
	m.Map(plan)
	file := filepath.Join(env.Vars[source.VarTogoHome], "run", "follow-"+env.SessionID+".codex-live.json")
	st, err := os.Stat(file)
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("saved file: %v, %v", st, err)
	}
	source.RemoveFollows(env.Vars[source.VarTogoHome], env.SessionID)
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Fatalf("the file stays after the session is removed: %v", err)
	}
}
