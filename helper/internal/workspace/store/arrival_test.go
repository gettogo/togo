package store

import (
	"testing"
	"time"
)

// A question asked in a turn the terminal has not read yet waits on a run
// of its own; then the turn itself is read and becomes the active run. The
// agent still waits on the question, so an answer to it is taken, not
// refused as closed.
func TestAQuestionAheadOfItsTurnStaysAnswerable(t *testing.T) {
	s, _ := openTest(t)
	recovered(t, s)
	seedConversation(t, s, "c1")
	f := newFeed(s, "c1")
	f.read(t, 1, Reading{
		Runs: []RunUpdate{{Native: "request:q1", Phase: "waiting", StartedAt: time1}},
		Requests: []RequestUpdate{{RunNative: "request:q1", Native: "q1", Question: "Which way?", ResponseMode: "live", State: "open",
			Action: actionFor(), Choices: choicesFor()}},
	})
	f.read(t, 1, Reading{Runs: []RunUpdate{{Native: "turn-1", Phase: "running", StartedAt: time2}}})
	var q string
	if err := s.read.QueryRow(`SELECT id FROM request WHERE native = 'q1' AND state = 'open'`).Scan(&q); err != nil {
		t.Fatal(err)
	}
	if r := answer(t, s, "k1", q, "once"); r.State != "accepted" {
		t.Fatalf("the answer to a question the agent still waits on: %+v", r)
	}
}

// A live request gives way to a later ask under the same id, whatever
// became of that one since, and two runs that started in the same
// millisecond are told apart. An ask under another id changes nothing.
func TestALaterAskUnderTheSameIDTakesOver(t *testing.T) {
	for _, mode := range []string{"new", "stale", "answered-new", "equal-start", "equal-stale", "same-ms", "renew-before-claim", "other-id"} {
		t.Run(mode, func(t *testing.T) {
			s, _ := openTest(t)
			recovered(t, s)
			seedConversation(t, s, "c1")
			f := newFeed(s, "c1")
			first := openRequest(t, f, "q1")
			if mode == "renew-before-claim" {
				if x := answer(t, s, "k1", first, "once"); x.State != "accepted" {
					t.Fatal(x.State)
				}
			}
			start := time2
			if mode == "equal-start" || mode == "equal-stale" {
				start = time1
			}
			if mode == "same-ms" {
				start = time1.Add(500 * time.Microsecond)
			}
			name := "q1"
			if mode == "other-id" {
				name = "q2"
			}
			req := RequestUpdate{RunNative: "u2", Native: name, Question: "Again?", ResponseMode: "live", State: "open", Action: actionFor(), Choices: choicesFor()}
			f.read(t, 1, Reading{Runs: []RunUpdate{{Native: "u2", Phase: "waiting", StartedAt: start}}, Requests: []RequestUpdate{req}})
			var second string
			if err := s.read.QueryRow("SELECT q.id FROM request q JOIN run r ON q.run=r.id WHERE r.native='u2'").Scan(&second); err != nil {
				t.Fatal(err)
			}
			if mode == "renew-before-claim" {
				if claim(t, s, effectOf(t, s, "k1"), f, "k1").Claimed {
					t.Error("stale claim")
				}
				return
			}
			id, want := second, "accepted"
			switch mode {
			case "answered-new":
				req.State = "answered"
				req.ChoiceID = "once"
				f.read(t, 1, Reading{Requests: []RequestUpdate{req}})
				fallthrough
			case "stale", "equal-stale":
				id, want = first, "refused"
			case "other-id":
				id = first
			}
			x := answer(t, s, "k3", id, "once")
			if x.State != want {
				t.Errorf("got %s/%s want %s", x.State, x.Reason, want)
			}
		})
	}
}
