package codex

import (
	"strings"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/coverage"
	"github.com/gettogo/togo/helper/internal/harness/e2e/support"
	"github.com/gettogo/togo/helper/internal/harness/enginetest"
	"github.com/gettogo/togo/helper/internal/harness/sessiongen"
)

// A turn as it runs: the reply streams in, the plan and the changed file
// show, and the status block carries the thread's model, effort and
// approval policy, the context the last request filled and the account's
// rate limits, from the app-server's own notifications.
func TestCodexLiveTurn(t *testing.T) {
	t.Parallel()
	coverage.Covers(t, "generated", "codex/capability/chat.stream", "codex/capability/plan",
		"codex/capability/status", "codex/capability/status.usage", "codex/capability/status.context")
	c := codexStart(t, 71, nil, sessiongen.Turn{Say: 20})
	support.SettleUntil(c.r, 1)
	c.joined(t)
	c.p.Plan = true
	release := c.hold(t, sessiongen.Turn{Say: 60, Tools: 1, Output: 40}, method("item/agentMessage/delta"))
	st := c.r.SettleUntil(support.Quick, func(st enginetest.State) bool {
		for _, it := range support.Items(st, support.OfKind(harness.KindAssistant)) {
			if it.Assistant.Partial {
				return true
			}
		}
		return false
	})
	if !st.Mission.Summary.Working {
		t.Error("the turn runs and the summary is not working")
	}
	var partial harness.Item
	for _, it := range support.Items(st, support.OfKind(harness.KindAssistant)) {
		if it.Assistant.Partial {
			partial = it
		}
	}
	plan := 0
	for _, sec := range st.Mission.Sections {
		if sec.Kind == harness.SectionPlan {
			plan += len(sec.Rows)
		}
	}
	if plan != 3 {
		t.Errorf("%d plan rows while the turn runs, want 3", plan)
	}
	release()
	st = c.r.SettleUntil(support.Quick, func(st enginetest.State) bool { return support.HasPrompt(2)(st) && !st.Mission.Summary.Working })
	final, ok := latestOf(st, partial.ID)
	if !ok || final.Assistant.Partial || !strings.HasPrefix(final.Assistant.Text, partial.Assistant.Text) || len(final.Assistant.Text) <= len(partial.Assistant.Text) {
		t.Errorf("streamed %q, then %+v", partial.Assistant.Text, final.Assistant)
	}
	s := support.StatusOf(st)
	if s.Model != sessiongen.CodexModel || s.Effort != sessiongen.CodexEffort || s.Mode != sessiongen.CodexPolicy {
		t.Errorf("status %+v, want the thread's model, effort and approval policy", s)
	}
	if s.ContextPercent == nil || *s.ContextPercent <= 0 {
		t.Errorf("no context use: %+v", s.ContextPercent)
	}
	labels := []string{}
	for _, m := range s.Meters {
		labels = append(labels, m.Label)
		if m.Resets == nil {
			t.Errorf("meter %s has no reset time", m.Label)
		}
	}
	if strings.Join(labels, ",") != "5 hour limit,Weekly limit" {
		t.Errorf("meters %q", labels)
	}
	if changes := sectionRows(st, harness.SectionChanges); changes == 0 {
		t.Error("the changed file is not shown")
	}
	support.NothingRuns(t, st)
}

// The plan of a thread reaches the helper only as turn/plan/updated
// notifications; the thread/resume a restarted helper joins with holds
// turns and items and no plan. The helper keeps the plan it last saw
// under TOGO_HOME/run and shows it again when it joins the same thread
// (#159). The changed files are not kept: the engine reads them from git,
// and a folder that is not a repository shows none after a restart, as
// before.
func TestCodexRestartKeepsThePlan(t *testing.T) {
	t.Parallel()
	coverage.Covers(t, "generated", "codex/capability/plan", "codex/lifecycle/helper_restart")
	c := codexStart(t, 73, nil)
	c.joined(t)
	c.p.Plan = true
	c.add(t, sessiongen.Turn{Say: 20, Tools: 1, Output: 20})
	before := c.r.SettleUntil(support.Quick, func(st enginetest.State) bool {
		return support.HasPrompt(1)(st) && !st.Mission.Summary.Working
	})
	if sectionRows(before, harness.SectionPlan) != 3 || sectionRows(before, harness.SectionChanges) != 1 {
		t.Fatalf("before the restart: %d plan rows, %d changed files", sectionRows(before, harness.SectionPlan), sectionRows(before, harness.SectionChanges))
	}
	c.r.Restart()
	after := support.SettleUntil(c.r, 1)
	if p, ch := sectionRows(after, harness.SectionPlan), sectionRows(after, harness.SectionChanges); p != 3 || ch != 0 {
		t.Fatalf("after the restart: %d plan rows, %d changed files, want 3 and 0", p, ch)
	}
	// A later notice replaces the restored rows and does not add to them.
	c.add(t, sessiongen.Turn{Say: 20, Tools: 1, Output: 20})
	later := c.r.SettleUntil(support.Quick, func(st enginetest.State) bool {
		return support.HasPrompt(2)(st) && !st.Mission.Summary.Working
	})
	if p, ch := sectionRows(later, harness.SectionPlan), sectionRows(later, harness.SectionChanges); p != 3 || ch != 1 {
		t.Fatalf("after the next turn: %d plan rows, %d changed files, want 3 and 1", p, ch)
	}
}

// In a repository the changed files after a restart are git's, with git's
// words and no line counts of a notice from before; after a commit the
// next restart shows none.
func TestCodexRestartShowsChangesFromGit(t *testing.T) {
	t.Parallel()
	coverage.Covers(t, "generated", "codex/capability/changes", "codex/lifecycle/helper_restart")
	c := codexStart(t, 75, func(o *enginetest.Options) { o.Git = true })
	c.joined(t)
	support.GitTree(t, c.e.Cwd)
	c.p.Plan = true
	c.add(t, sessiongen.Turn{Say: 20, Tools: 1, Output: 20})
	c.r.SettleUntil(support.Quick, func(st enginetest.State) bool {
		return support.HasPrompt(1)(st) && !st.Mission.Summary.Working
	})
	c.r.Restart()
	c.r.SettleUntil(support.DriveLimit, func(st enginetest.State) bool {
		return support.HasPrompt(1)(st) && support.ChangesAre(support.ChangesAtStart)(st)
	})
	support.GitIn(t, c.e.Cwd, "add", "-A")
	support.GitIn(t, c.e.Cwd, "commit", "-qm", "all")
	c.r.Restart()
	st := c.r.SettleUntil(support.DriveLimit, func(st enginetest.State) bool {
		return support.HasPrompt(1)(st) && sectionRows(st, harness.SectionChanges) == 0
	})
	if sectionRows(st, harness.SectionPlan) != 3 {
		t.Errorf("%d plan rows after the second restart, want 3", sectionRows(st, harness.SectionPlan))
	}
}

// After a restart, a conversation the desk starts with /new does not show
// the plan or the changed files of the one it left.
func TestCodexRestartThenNewConversationShowsNoOldPlan(t *testing.T) {
	t.Parallel()
	c := codexStart(t, 74, nil)
	c.joined(t)
	c.p.Plan = true
	c.add(t, sessiongen.Turn{Say: 20, Tools: 1, Output: 20})
	c.r.SettleUntil(support.Quick, func(st enginetest.State) bool {
		return support.HasPrompt(1)(st) && !st.Mission.Summary.Working
	})
	c.r.Restart()
	restored := support.SettleUntil(c.r, 1)
	if sectionRows(restored, harness.SectionPlan) != 3 {
		t.Fatalf("after the restart: %d plan rows, want 3", sectionRows(restored, harness.SectionPlan))
	}
	c.p.Plan = false
	c.add(t, sessiongen.Turn{New: true, Say: 10})
	fresh := c.r.SettleUntil(support.Quick, func(st enginetest.State) bool {
		return st.Epoch != restored.Epoch && len(support.Items(st, isPrompt)) == 1 && !st.Mission.Summary.Working
	})
	if p, ch := sectionRows(fresh, harness.SectionPlan), sectionRows(fresh, harness.SectionChanges); p != 0 || ch != 0 {
		t.Fatalf("the new conversation shows %d plan rows and %d changed files of the old one", p, ch)
	}
	// Another restart brings back nothing of the old conversation either.
	c.r.Restart()
	again := c.r.SettleUntil(support.Quick, func(st enginetest.State) bool {
		return len(support.Items(st, isPrompt)) == 1 && !st.Mission.Summary.Working
	})
	if p, ch := sectionRows(again, harness.SectionPlan), sectionRows(again, harness.SectionChanges); p != 0 || ch != 0 {
		t.Fatalf("after a second restart: %d plan rows, %d changed files of the old conversation", p, ch)
	}
}

// joined waits until the helper has joined the terminal's thread, so what
// is written next reaches it as it happens.
func (c *codexSession) joined(t *testing.T) {
	t.Helper()
	for deadline := time.Now().Add(support.Quick); len(c.s.CallsOf("thread/resume")) == 0 || c.s.Conns() == 0; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the helper never joined the thread")
		}
	}
	c.r.Settle(time.Second)
}

func sectionRows(st enginetest.State, kind string) int {
	n := 0
	for _, sec := range st.Mission.Sections {
		if sec.Kind == kind {
			n += len(sec.Rows)
		}
	}
	return n
}

func latestOf(st enginetest.State, id string) (harness.Item, bool) {
	for _, it := range support.Items(st, func(it harness.Item) bool { return it.ID == id }) {
		return it, true
	}
	return harness.Item{}, false
}
