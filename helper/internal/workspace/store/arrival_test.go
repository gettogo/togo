package store

import "testing"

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
