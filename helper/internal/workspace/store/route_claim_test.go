package store

import (
	"testing"

	"github.com/gettogo/togo/helper/internal/wire/workspace"
)

func TestScalarRouteLossKeepsTheClaim(t *testing.T) {
	for _, tc := range []struct {
		name      string
		uncertain bool
	}{{"acknowledged", false}, {"uncertain", true}} {
		t.Run(tc.name, func(t *testing.T) {
			s, _ := openTest(t)
			recovered(t, s)
			seedConversation(t, s, "c1")
			f := newFeed(s, "c1")
			id := openRequest(t, f, "q1")
			ask := RequestUpdate{RunNative: "u1", Native: "q1", Question: "Run the tests?", ResponseMode: "live", State: "open", Action: workspace.Action{Kind: "question", Target: "shop"}, Choices: choicesFor()}
			f.read(t, 1, Reading{Requests: []RequestUpdate{ask}})
			answer(t, s, "k3", id, "once")
			if !claim(t, s, effectOf(t, s, "k3"), f, "k3").Claimed {
				t.Fatal("not claimed")
			}
			if tc.uncertain {
				recordAnswer(t, s, AnswerAmbiguous, "")
			}
			ask.ResponseMode = "terminal"
			f.read(t, 1, Reading{Requests: []RequestUpdate{ask}})
			if !tc.uncertain {
				recordAnswer(t, s, AnswerAcknowledged, "")
				wantReceipt(t, s, "k3", "applied", "")
				return
			}
			ask.ResponseMode = "live"
			f.read(t, 1, Reading{Requests: []RequestUpdate{ask}})
			retry := answer(t, s, "other", id, "deny")
			if retry.State != "refused" || retry.Reason != "answer_uncertain" {
				t.Fatalf("second submission %s/%s", retry.State, retry.Reason)
			}
		})
	}
}
