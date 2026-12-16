package store

import (
	"testing"
)

// moveQ1 ends run u1 and moves its open request q1 to a run of its own.
func moveQ1(f *feed) Reading {
	return Reading{
		Runs: []RunUpdate{{Native: "u1", Phase: "completed", StartedAt: time1, EndedAt: time2},
			{Native: "q1-run", Phase: "waiting", StartedAt: time2}},
		Requests: []RequestUpdate{{RunNative: "q1-run", MovedFrom: "u1", Native: "q1", Question: "Run the tests?",
			ResponseMode: "live", State: "open", Action: actionFor(), Choices: choicesFor()}},
	}
}

// A request still open when its turn ends moves to a run of its own and
// keeps its id, so a card on a phone still names it. An answer not yet
// sent is withdrawn as changed, so the client shows the card again.
func TestARequestMovedToAnotherRunKeepsItsID(t *testing.T) {
	s, _ := openTest(t)
	recovered(t, s)
	seedConversation(t, s, "c1")
	f := newFeed(s, "c1")
	q := openRequest(t, f, "q1")
	var oldRun string
	var oldRev int64
	s.read.QueryRow(`SELECT run, rev FROM request WHERE id = ?`, q).Scan(&oldRun, &oldRev)
	answer(t, s, "a1", q, "once")
	before := must[string](t)(s.Head(ctx))
	f.read(t, 1, moveQ1(f))
	var n int
	var run, state string
	var newRev int64
	s.read.QueryRow(`SELECT COUNT(*) FROM request`).Scan(&n)
	s.read.QueryRow(`SELECT run, state, rev FROM request WHERE id = ?`, q).Scan(&run, &state, &newRev)
	if n != 1 || run == oldRun || state != "open" || newRev <= oldRev {
		t.Fatalf("after the move: %d requests, run %s (was %s), %s, rev %d (was %d)", n, run, oldRun, state, newRev, oldRev)
	}
	if st, reason := receipt(t, s, "a1"); st != "withdrawn" || reason != reasonRequestChanged {
		t.Fatalf("queued answer: %s %s", st, reason)
	}
	ev := must[*Event](t)(s.Follow(ctx, FollowRequest{After: before}))
	found := false
	for _, it := range ev.Put {
		found = found || identity(it).ID == q
	}
	if !found {
		t.Fatal("the move did not reach followers in its batch")
	}
	r := answer(t, s, "a2", q, "once")
	if r.State != "accepted" || r.RunID != run {
		t.Fatalf("answer to the moved request %+v", r)
	}
}

// An answer already sent follows its request and is settled by that
// request and its choice, now under the new run.
func TestAnAnswerSentBeforeAMoveIsSettledByTheSameRequest(t *testing.T) {
	s, _ := openTest(t)
	recovered(t, s)
	seedConversation(t, s, "c1")
	f := newFeed(s, "c1")
	q := openRequest(t, f, "q1")
	answer(t, s, "a1", q, "once")
	claim(t, s, effectOf(t, s, "a1"), f, "q1")
	s.RecordDispatch(ctx, effectOf(t, s, "a1"), Sent)
	f.read(t, 1, moveQ1(f))
	if st, _ := receipt(t, s, "a1"); st == "applied" || st == "withdrawn" {
		t.Fatalf("a sent answer after the move: %s", st)
	}
	f.read(t, 10, Reading{Requests: []RequestUpdate{{RunNative: "q1-run", Native: "q1", State: "answered", ChoiceID: "once", Position: f.pos + 3}}})
	if st, reason := receipt(t, s, "a1"); st != "settled" || reason != "closed_as_sent" {
		t.Fatalf("answer after its moved request closed with its choice: %s %s", st, reason)
	}
	if state, owner := requestState(t, s, q); state != "answered" || owner != "" {
		t.Fatalf("request %s by %q", state, owner)
	}
}

// A move named in the same reading as the run's end keeps the request
// open; the end does not cancel what has moved away.
func TestAMoveInTheReadingThatEndsTheRunKeepsTheRequestOpen(t *testing.T) {
	s, _ := openTest(t)
	recovered(t, s)
	seedConversation(t, s, "c1")
	f := newFeed(s, "c1")
	q := openRequest(t, f, "q1")
	f.read(t, 1, moveQ1(f))
	if state, _ := requestState(t, s, q); state != "open" {
		t.Fatalf("moved request %s", state)
	}
}
