package codex

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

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
	// After the recorded turn started, as the notices were.
	plan.At, diff.At = time.Unix(1794000100, 0), time.Unix(1794000101, 0)
	return plan, diff
}

// until waits for cond, which the helper's background write makes true.
func until(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for deadline := time.Now().Add(30 * time.Second); !cond(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
	}
}

// saved waits until the plan of turn is on disk for the session.
func saved(t *testing.T, env harness.Env, turn string) {
	t.Helper()
	until(t, "the saved plan", func() bool { k := loadKept(env); return k.Plan != nil && k.Plan.Turn == turn })
}

const planTurn = "019a0000-0000-7000-8000-0000000000a2"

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
// plan it saw, once, whatever order the records come. The changed files
// are not drawn: the engine reads them from git.
func TestRestartDrawsThePlanAgain(t *testing.T) {
	env := keptEnv(t)
	plan, diff := noticeRecords(t)
	m := NewAppServer(env)
	m.Map(resumeOf(t, threadA, 1794000000))
	m.Map(plan)
	m.Map(diff)
	saved(t, env, planTurn)

	after := NewAppServer(env)
	items, ops := after.Map(resumeOf(t, threadA, 1794000000))
	p, ok := sectionOf(ops, harness.SectionPlan)
	if !ok || len(p.Rows) != 3 || p.Rows[1].State != harness.RowActive {
		t.Fatalf("plan after the restart: %+v", p)
	}
	if c, ok := sectionOf(ops, harness.SectionChanges); ok {
		t.Fatalf("the restart drew changed files: %+v", c)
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
// helper shows none of it, and what a desk /new removes does not come back
// with the next restart.
func TestKeptPlanBelongsToItsConversation(t *testing.T) {
	env := keptEnv(t)
	plan, _ := noticeRecords(t)
	m := NewAppServer(env)
	m.Map(resumeOf(t, threadA, 1794000000))
	m.Map(plan)
	saved(t, env, planTurn)

	other := NewAppServer(env)
	_, ops := other.Map(resumeOf(t, threadB, 1794000100))
	if _, has := sectionOf(ops, harness.SectionPlan); has {
		t.Fatalf("another conversation drew the plan: %+v", ops)
	}

	// The desk resumes another conversation: the server loaded it after
	// the helper first asked.
	m.Map(lateOf(t, resumeOf(t, threadB, 1794000100)))
	until(t, "the plan to be forgotten", func() bool { return loadKept(env).Thread == "" })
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
	saved(t, env, planTurn)
	started := `{"method": "turn/started", "params": {"threadId": "` + threadB + `", "turn": {"id": "019a0000-0000-7000-8000-0000000000f1", "items": [], "status": "inProgress", "startedAt": 1794009000}}}`
	m.Map(harness.Record{At: t0, Data: []byte(started)})
	if got := m.State()["harness_session"]; got != threadB {
		t.Fatalf("main thread %q, want %q", got, threadB)
	}
	until(t, "the plan to be forgotten", func() bool { return loadKept(env).Thread == "" })
}

// A connection that drops and comes back (or a Codex that restarts on the
// same thread) does not delete the plan: the thread and the turns of its
// resume decide whether it is still current.
func TestKeptPlanSurvivesAClose(t *testing.T) {
	env := keptEnv(t)
	plan, _ := noticeRecords(t)
	m := NewAppServer(env)
	m.Map(resumeOf(t, threadA, 1794000000))
	m.Map(plan)
	saved(t, env, planTurn)
	m.Map(harness.Record{At: t0, Data: []byte(`{"method":"rpc/closed"}`)})
	_, ops := m.Map(resumeOf(t, threadA, 1794000000))
	if p, _ := sectionOf(ops, harness.SectionPlan); len(p.Rows) != 3 {
		t.Fatalf("plan after the reconnect: %+v", p)
	}
	if k := loadKept(env); k.Plan == nil {
		t.Fatal("a close deleted the saved plan")
	}
}

// Codex ran a turn while the helper was down: the saved steps are of an
// older turn and are not drawn as the current plan.
func TestKeptPlanIsDroppedWhenALaterTurnStarted(t *testing.T) {
	env := keptEnv(t)
	plan, _ := noticeRecords(t)
	m := NewAppServer(env)
	m.Map(resumeOf(t, threadA, 1794000000))
	m.Map(plan)
	saved(t, env, planTurn)

	// In this order: the later turn deletes the saved plan.
	for _, c := range []struct {
		name      string
		startedAt int64
		drawn     bool
	}{{"older turn", 1794000000, true}, {"later turn", 1794000500, false}} {
		_, ops := NewAppServer(env).Map(resumeOf(t, threadA, c.startedAt))
		if _, drawn := sectionOf(ops, harness.SectionPlan); drawn != c.drawn {
			t.Errorf("%s: plan drawn %v", c.name, drawn)
		}
	}
	until(t, "the stale plan to be deleted", func() bool { return loadKept(env).Thread == "" })
}

// A subagent's plan notice that comes before the main thread's resume does
// not replace the main thread's saved plan.
func TestSubagentNoticeBeforeTheJoinKeepsTheSavedPlan(t *testing.T) {
	env := keptEnv(t)
	plan, _ := noticeRecords(t)
	m := NewAppServer(env)
	m.Map(resumeOf(t, threadA, 1794000000))
	m.Map(plan)
	saved(t, env, planTurn)

	after := NewAppServer(env)
	sub := strings.ReplaceAll(string(plan.Data), threadA, threadB)
	sub = strings.ReplaceAll(sub, planTurn, "019a0000-0000-7000-8000-0000000000c3")
	after.Map(harness.Record{At: plan.At, Data: []byte(sub)})
	if after.kept.Plan == nil || after.kept.Thread != threadA || after.kept.Plan.Turn != planTurn {
		t.Fatalf("the subagent's notice replaced the saved plan: %+v", after.kept)
	}
	_, ops := after.Map(resumeOf(t, threadA, 1794000000))
	if p, _ := sectionOf(ops, harness.SectionPlan); len(p.Rows) != 3 {
		t.Fatalf("plan after the join: %+v", p)
	}
}

func TestKeptPlanIgnoresDamagedAndOversizedFiles(t *testing.T) {
	env := keptEnv(t)
	run := filepath.Join(env.Vars[source.VarTogoHome], "run")
	if err := os.MkdirAll(run, 0o700); err != nil {
		t.Fatal(err)
	}
	long := strings.Repeat("x", 5000)
	for _, body := range []string{`{"id":"not json"}`, `{"id":"{\"thread\":\"zz\"}"}`, `{`,
		`{"id":"{\"thread\":\"` + threadA + `\",\"plan\":{\"turn\":\"` + long + `\"}}"}`} {
		if err := os.WriteFile(filepath.Join(run, "follow-"+env.SessionID+".codex-live.json"), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if k := NewAppServer(env).kept; k.Thread != "" {
			t.Fatalf("read %+v from %s", k, body)
		}
	}
}

// Over-long step text in a file is clipped, as the live notice's is.
func TestKeptPlanClipsLongSteps(t *testing.T) {
	env := keptEnv(t)
	plan, _ := noticeRecords(t)
	long := strings.Repeat("s", 5000)
	m := NewAppServer(env)
	m.Map(resumeOf(t, threadA, 1794000000))
	m.Map(plan)
	saved(t, env, planTurn)
	k := loadKept(env)
	k.Plan.Rows[0].Title, k.Plan.Body.Current = long, long
	b, _ := json.Marshal(k)
	source.SaveFollowed(env, keepName, string(b))
	got := loadKept(env)
	if len(got.Plan.Rows[0].Title) >= 1000 || len(got.Plan.Body.Current) >= 1000 {
		t.Fatalf("read steps of %d and %d bytes", len(got.Plan.Rows[0].Title), len(got.Plan.Body.Current))
	}
}

func TestKeptPlanFileIsPrivateAndRemovedWithTheSession(t *testing.T) {
	env := keptEnv(t)
	plan, _ := noticeRecords(t)
	m := NewAppServer(env)
	m.Map(resumeOf(t, threadA, 1794000000))
	m.Map(plan)
	saved(t, env, planTurn)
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

// Notices arrive while a session holds its lock: the write is not done on
// the caller's goroutine, and the last one written is the last one seen.
func TestKeptPlanWritesInOrder(t *testing.T) {
	env := keptEnv(t)
	plan, _ := noticeRecords(t)
	m := NewAppServer(env)
	m.Map(resumeOf(t, threadA, 1794000000))
	var last string
	for i := range 50 {
		last = "019a0000-0000-7000-8000-" + fmt.Sprintf("%012d", i)
		m.Map(harness.Record{At: plan.At, Data: []byte(strings.ReplaceAll(string(plan.Data), planTurn, last))})
	}
	saved(t, env, last)
}
