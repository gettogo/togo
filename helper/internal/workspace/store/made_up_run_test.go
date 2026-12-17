package store

import (
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/wire/workspace"
)

// An acknowledged answer ends the run made up for its request with it: a
// helper that stops right after that leaves nothing waiting for ever. The
// conversation goes back to the agent's own run, and a run the agent
// reported is left for the agent to end.
func TestAnAcknowledgedAnswerEndsTheRunMadeUpForItsRequest(t *testing.T) {
	for _, own := range []string{"", "turn-1"} {
		s, _ := openTest(t)
		recovered(t, s)
		seedConversation(t, s, "c1")
		f := newFeed(s, "c1")
		made := MadeUpRun("q1")
		runs := []RunUpdate{{Native: made, Phase: "waiting", StartedAt: time.Unix(2, 0)}}
		if own != "" {
			runs = append([]RunUpdate{{Native: own, Phase: "running", StartedAt: time.Unix(1, 0)}}, runs...)
		}
		f.read(t, 1, Reading{Runs: runs, Requests: []RequestUpdate{{RunNative: made, Native: "q1", Question: "Run the tests?", ResponseMode: "live",
			State: "open", Action: actionFor(), Choices: choicesFor()}}})
		var q string
		if err := s.read.QueryRow(`SELECT id FROM request WHERE native = 'q1'`).Scan(&q); err != nil {
			t.Fatal(err)
		}
		answer(t, s, "k3", q, "once")
		if !claim(t, s, effectOf(t, s, "k3"), f, "k3").Claimed {
			t.Fatal("answer not claimed")
		}
		recordAnswer(t, s, AnswerAcknowledged, "")
		run := func(native string) (phase string, ended int64) {
			t.Helper()
			if err := s.read.QueryRow(`SELECT phase, ended_at FROM run WHERE native = ?`, native).Scan(&phase, &ended); err != nil {
				t.Fatal(err)
			}
			return phase, ended
		}
		if phase, ended := run(made); phase != "completed" || ended == 0 {
			t.Errorf("own run %q: the made up run is %s, ended %d", own, phase, ended)
		}
		var active string
		if err := s.read.QueryRow(`SELECT COALESCE((SELECT native FROM run WHERE id = active_run), '') FROM conversation WHERE id = 'c1'`).Scan(&active); err != nil {
			t.Fatal(err)
		}
		if active != own {
			t.Errorf("the conversation runs %q, want %q", active, own)
		}
		if own != "" {
			if phase, ended := run(own); phase != "running" || ended != 0 {
				t.Errorf("the agent's own run is %s, ended %d", phase, ended)
			}
		}
		wantReceipt(t, s, "k3", "applied", "")
		wantOutcome(t, s, q, &workspace.Outcome{Decision: "answered", ChoiceID: "once"})
	}
}
