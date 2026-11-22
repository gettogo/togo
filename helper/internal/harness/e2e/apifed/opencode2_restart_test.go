package apifed

import (
	"strings"
	"testing"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/coverage"
	"github.com/gettogo/togo/helper/internal/harness/e2e/support"
	"github.com/gettogo/togo/helper/internal/harness/enginetest"
	"github.com/gettogo/togo/helper/internal/harness/sessiongen"
)

// TestOpenCode2HelperRestart: the helper restarts at several points of a
// 2.x session, as `togo update` does while the agent runs: between turns,
// in the middle of a turn, and stopped for a while as the agent works on.
// The restarted helper finds the agent's server it started (its record
// under TOGO_HOME/run), reads the conversation's past through the paged
// messages route, and shows what the agent did while it was down: the
// prompts, the replies and a background shell started meanwhile. Apart
// from the known fault, the chat after a restart is the chat before it.
// Long mode crosses the history's 2,000-record bound: the chat says the
// earlier messages are in the terminal.
func TestOpenCode2HelperRestart(t *testing.T) {
	t.Parallel()
	coverage.Covers(t, "generated", "opencode2/lifecycle/helper_restart")
	n := support.Scale(60, 560)
	turns := make([]sessiongen.Turn, n)
	for i := range turns {
		turns[i] = sessiongen.Turn{Say: 20, Tools: 1, Output: 20}
	}
	s := oc2Start(t, 61, nil, turns...)
	port := s.r.ServerPort()
	live := support.SettleUntil(s.r, n)
	support.CheckEdge(t, "start", live, s.l)

	// Between turns.
	s.r.Restart()
	after := support.SettleUntil(s.r, n)
	support.CheckEdge(t, "restart between turns", after, s.l)
	support.Fail(t, "restart between turns", support.Restarted(live, after))
	if s.r.ServerPort() != port || len(s.api.Posts()) != 0 {
		t.Errorf("the restart did not find the server again: port %d then %d, calls %+v", port, s.r.ServerPort(), s.api.Posts())
	}
	paged := false
	for _, c := range s.historyReads() {
		paged = paged || strings.Contains(c.Path, "cursor=") && !strings.Contains(c.Path, "order=")
	}
	if !paged {
		t.Errorf("the history was not read past its first page: %+v", s.historyReads())
	}
	if support.LongMode() != noticeWith(after, "Earlier messages are not shown here") {
		t.Errorf("long mode %v, notice of earlier messages %v", support.LongMode(), noticeWith(after, "Earlier messages"))
	}

	// In the middle of a turn: the turn goes on, its reply is shown.
	var msg string
	s.do(t, func() (err error) { msg, err = s.p.Hold(s.l, "Held over a restart"); return err })
	support.WaitFor(t, s.r, "the held turn", func(st enginetest.State) bool { return st.Mission.Summary.Working })
	s.r.Restart()
	support.WaitFor(t, s.r, "the held prompt after the restart", shown("Held over a restart"))
	s.do(t, func() error { return s.p.Finish(s.l, msg) })
	st := support.WaitFor(t, s.r, "the held turn's reply", func(st enginetest.State) bool {
		_, ok := latestByID(st)[s.l.Truth.Last]
		return ok && !st.Mission.Summary.Working
	})
	support.Fail(t, "restart mid-turn", enginetest.Without(enginetest.Check(st, enginetest.Facts{Truth: s.l.Truth, Over: true}), support.Known...))

	// Down while the agent works: three turns and a shell left running.
	s.r.Stop()
	s.add(t, sessiongen.Turn{Prompt: "While down 1", Say: 20, Tools: 1}, sessiongen.Turn{Prompt: "While down 2", Say: 20},
		sessiongen.Turn{Prompt: "While down 3", Say: 20, Jobs: 1})
	s.r.Start()
	st = support.WaitFor(t, s.r, "what the agent did while the helper was down", func(st enginetest.State) bool {
		_, ok := latestByID(st)[s.l.Truth.Last]
		return ok && shown("While down 1")(st) && shown("While down 3")(st) && len(rows(st, harness.SectionBackground)) == 1
	})
	support.CheckEdge(t, "after the helper was down", st, s.l)
	if s.r.ServerPort() != port {
		t.Errorf("a new server was started: port %d, was %d", s.r.ServerPort(), port)
	}
	before := st
	s.r.Restart()
	again := support.WaitFor(t, s.r, "the same chat after one more restart", func(st enginetest.State) bool {
		return len(support.UserPrompts(st)) == len(support.UserPrompts(before)) && len(rows(st, harness.SectionBackground)) == 1
	})
	support.Fail(t, "restore twice", support.Restarted(before, again))
}

// TestOpenCode2RestartKeepsTurnsAndSubagents: after a helper restart, a 2.x
// chat shows the turns and the subagents of the past, and what the
// subagents did, as it did before the restart (#160). The turns are
// rebuilt from the messages route (a prompt opens one, the idle marker
// ends it) and the subagents from the child sessions route and their own
// messages.
func TestOpenCode2RestartKeepsTurnsAndSubagents(t *testing.T) {
	t.Parallel()
	s := oc2Start(t, 62, nil, sessiongen.Turn{Say: 40, Tools: 1}, sessiongen.Turn{Say: 30, Agents: &sessiongen.Batch{Size: 2, Steps: 1}})
	live := support.SettleUntil(s.r, 2)
	count := func(st enginetest.State) (turns, agents, inChild, childTurns int, working bool) {
		for _, it := range latestByID(st) {
			switch {
			case it.Turn != nil && it.Parent == "":
				turns++
			case it.Agent != nil:
				agents++
			case it.Turn != nil && strings.HasPrefix(it.Parent, "agent-"):
				childTurns++
			case strings.HasPrefix(it.Parent, "agent-"):
				inChild++
			}
		}
		return turns, agents, inChild, childTurns, st.Mission.Summary.Working
	}
	t1, a1, c1, k1, _ := count(live)
	if t1 != 2 || a1 != 2 || c1 == 0 || k1 != a1 {
		t.Fatalf("before the restart: %d turns, %d subagents, %d subagent items", t1, a1, c1)
	}
	s.r.Restart()
	support.SettleUntil(s.r, 2)
	// The subagents are read after the conversation's own past is shown,
	// so they come a little later.
	after := support.WaitFor(t, s.r, "the subagents and what they did", func(st enginetest.State) bool {
		_, agents, inChild, childTurns, _ := count(st)
		return agents == a1 && inChild == c1 && childTurns == k1
	})
	t2, a2, c2, k2, working := count(after)
	if t2 != t1 || a2 != a1 || c2 != c1 || k2 != k1 || working {
		t.Fatalf("after the restart: %d turns, %d subagents, %d subagent items, %d subagent turns, working %v; before: %d, %d, %d", t2, a2, c2, k2, working, t1, a1, c1)
	}
	for _, it := range latestByID(after) {
		if (it.Turn != nil && it.Turn.State == harness.StateRunning) || (it.Agent != nil && it.Agent.State == harness.StateRunning) {
			t.Errorf("%s still runs after its end was in the past: %+v", it.ID, it)
		}
	}
	if len(support.UserPrompts(after)) != 2 {
		t.Fatalf("the prompts are gone: %d", len(support.UserPrompts(after)))
	}
}

// TestOpenCode2RestartMidTurnKeepsTheTurn: when the helper restarts while a
// 2.x turn runs, what the agent does for the rest of the turn belongs to
// it, and the turn ends (#160). The restarted mapper takes the prompt with
// no idle marker after it as the running turn.
func TestOpenCode2RestartMidTurnKeepsTheTurn(t *testing.T) {
	t.Parallel()
	s := oc2Start(t, 63, nil, sessiongen.Turn{Say: 40, Tools: 1})
	support.SettleUntil(s.r, 1)
	var msg string
	s.do(t, func() (err error) { msg, err = s.p.Hold(s.l, "Held over a restart"); return err })
	support.WaitFor(t, s.r, "the held turn", func(st enginetest.State) bool { return st.Mission.Summary.Working })
	s.r.Restart()
	support.WaitFor(t, s.r, "the held prompt after the restart", shown("Held over a restart"))
	support.WaitFor(t, s.r, "the held turn still running after the restart", func(st enginetest.State) bool { return st.Mission.Summary.Working })
	s.do(t, func() error { return s.p.Finish(s.l, msg) })
	st := support.WaitFor(t, s.r, "the reply and the end of the turn", func(st enginetest.State) bool {
		it, ok := latestByID(st)[s.l.Truth.Last]
		return ok && it.TurnID != "" && !st.Mission.Summary.Working && turnState(st, it.TurnID) == harness.StateOK
	})
	reply := latestByID(st)[s.l.Truth.Last]
	for _, it := range support.UserPrompts(st) {
		if it.User.Text == "Held over a restart" && it.TurnID != reply.TurnID {
			t.Errorf("the reply is in turn %q, the prompt in %q", reply.TurnID, it.TurnID)
		}
	}
}

// turnState is the state of a turn item in the chat, "" when it is not there.
func turnState(st enginetest.State, id string) string {
	if it, ok := latestByID(st)[id]; ok && it.Turn != nil {
		return it.Turn.State
	}
	return ""
}
