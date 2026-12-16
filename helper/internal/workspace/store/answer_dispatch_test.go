package store

import (
	"testing"

	"github.com/gettogo/togo/helper/internal/wire/workspace"
)

// claimedAnswer opens q1 and claims an answer to it with choice, the way
// the dispatcher does before it calls the agent.
func claimedAnswer(t *testing.T, choice string) (*Store, *feed, string) {
	t.Helper()
	s, _ := openTest(t)
	recovered(t, s)
	seedConversation(t, s, "c1")
	f := newFeed(s, "c1")
	q := openRequest(t, f, "q1")
	answer(t, s, "k3", q, choice)
	if !claim(t, s, effectOf(t, s, "k3"), f, "k3").Claimed {
		t.Fatal("answer not claimed")
	}
	return s, f, q
}

func recordAnswer(t *testing.T, s *Store, outcome AnswerOutcome, reason string) {
	t.Helper()
	if err := s.RecordAnswer(ctx, effectOf(t, s, "k3"), outcome, reason); err != nil {
		t.Fatal(err)
	}
}

// The hook taking the reply, or the agent's server affirming it, is the
// acknowledgement of this very answer: applied, and the request is its.
func TestAnAcknowledgedAnswerIsApplied(t *testing.T) {
	s, _, q := claimedAnswer(t, "once")
	recordAnswer(t, s, AnswerAcknowledged, "")
	wantReceipt(t, s, "k3", "applied", "")
	if state, owner := requestState(t, s, q); state != "answered" || owner != "k3" {
		t.Fatalf("request %s by %q", state, owner)
	}
	wantOutcome(t, s, q, &workspace.Outcome{Decision: "answered", ChoiceID: "once"})
}

// An acknowledgement that comes after the record closed the request with
// our choice upgrades the settled answer; one after another choice does not.
func TestAnAcknowledgementAfterTheRecordFollowsTheRecord(t *testing.T) {
	s, f, _ := claimedAnswer(t, "once")
	f.read(t, 10, closure("answered", "allowed", "once"))
	recordAnswer(t, s, AnswerAcknowledged, "")
	wantReceipt(t, s, "k3", "applied", "")

	s, f, q := claimedAnswer(t, "once")
	f.read(t, 10, closure("answered", "denied", "deny"))
	recordAnswer(t, s, AnswerAcknowledged, "")
	wantReceipt(t, s, "k3", "settled", "closed_otherwise")
	wantOutcome(t, s, q, &workspace.Outcome{Decision: "denied", ChoiceID: "deny"})
}

// An acknowledgement never counts for a newer revision of the request.
func TestAnAcknowledgementAfterARenewalDoesNotCount(t *testing.T) {
	s, f, _ := claimedAnswer(t, "once")
	f.read(t, 1, Reading{Requests: []RequestUpdate{{RunNative: "u1", Native: "q1", Question: "Run the tests?", ExpiresAt: "2030-01-01T00:00:00Z",
		ResponseMode: "live", State: "open", Action: actionFor(), Choices: choicesFor()}}})
	recordAnswer(t, s, AnswerAcknowledged, "")
	wantReceipt(t, s, "k3", "uncertain", "delivery_unknown")
}

// Sent without an acknowledgement, the answer waits for the record.
func TestASentAnswerWaitsForTheRecord(t *testing.T) {
	s, f, _ := claimedAnswer(t, "once")
	recordAnswer(t, s, AnswerSent, "")
	wantReceipt(t, s, "k3", "accepted", "")
	f.read(t, 10, closure("answered", "allowed", "once"))
	wantReceipt(t, s, "k3", "settled", "closed_as_sent")
}

// An answer that may have gone out is uncertain at once.
func TestAnAmbiguousAnswerIsUncertain(t *testing.T) {
	s, _, q := claimedAnswer(t, "once")
	recordAnswer(t, s, AnswerAmbiguous, "")
	wantReceipt(t, s, "k3", "uncertain", "delivery_unknown")
	if state, owner := requestState(t, s, q); state != "uncertain" || owner != "k3" {
		t.Fatalf("request %s by %q", state, owner)
	}
}

// An answer proven not to have gone out is withdrawn and never sent again
// on its own; the request is open for a new answer.
func TestAnAnswerThatDidNotGoOutIsWithdrawn(t *testing.T) {
	s, _, q := claimedAnswer(t, "once")
	recordAnswer(t, s, AnswerNotSent, "request_changed")
	wantReceipt(t, s, "k3", "withdrawn", "request_changed")
	if state, owner := requestState(t, s, q); state != "open" || owner != "" {
		t.Fatalf("request %s by %q", state, owner)
	}
	if work := must[[]Work](t)(s.Select(ctx, 10)); len(work) != 0 {
		t.Fatalf("the withdrawn answer came back: %+v", work)
	}
}

// Another answer was first: refused, nothing sent, and the request is left
// for the record to close.
func TestAnAnswerBeatenByAnotherIsRefused(t *testing.T) {
	s, _, q := claimedAnswer(t, "once")
	recordAnswer(t, s, AnswerElsewhere, "")
	wantReceipt(t, s, "k3", "refused", "answered_elsewhere")
	if state, owner := requestState(t, s, q); state != "open" || owner != "" {
		t.Fatalf("request %s by %q", state, owner)
	}
}

// Only the process that claimed an answer records its outcome.
func TestAnotherProcessDoesNotRecordAnAnswer(t *testing.T) {
	s, f, _ := claimedAnswer(t, "once")
	s = reopen(t, s)
	f.s = s
	recovered(t, s)
	recordAnswer(t, s, AnswerAcknowledged, "")
	wantReceipt(t, s, "k3", "uncertain", "delivery_unknown")
}

// An answer accepted and never claimed before a restart was never sent:
// it is withdrawn, not tried again behind the person's back.
func TestAQueuedAnswerDoesNotSurviveARestart(t *testing.T) {
	s, _ := openTest(t)
	recovered(t, s)
	seedConversation(t, s, "c1")
	f := newFeed(s, "c1")
	q := openRequest(t, f, "q1")
	answer(t, s, "k3", q, "once")
	s = reopen(t, s)
	f.s = s
	recovered(t, s)
	if st, _ := receipt(t, s, "k3"); st != "withdrawn" {
		t.Fatalf("answer after a restart: %s", st)
	}
	if state, _ := requestState(t, s, q); state != "open" {
		t.Fatalf("request %s", state)
	}
}

// A request that can only be answered in the terminal says so in its
// response mode and takes no answer from here.
func TestATerminalOnlyRequestTakesNoAnswer(t *testing.T) {
	s, _ := openTest(t)
	recovered(t, s)
	seedConversation(t, s, "c1")
	f := newFeed(s, "c1")
	f.read(t, 1, Reading{
		Runs: []RunUpdate{{Native: "u1", Phase: "waiting", StartedAt: time1}},
		Requests: []RequestUpdate{{RunNative: "u1", Native: "q1", Question: "Pick two", ResponseMode: "terminal", State: "open",
			Action: actionFor(), Choices: choicesFor()}},
	})
	var q string
	s.read.QueryRow(`SELECT id FROM request WHERE native = 'q1'`).Scan(&q)
	if requestRecord(t, s, q).ResponseMode != "terminal" {
		t.Fatal("response mode lost")
	}
	if r := answer(t, s, "k3", q, "once"); r.State != "refused" || r.Reason != "terminal_only" {
		t.Fatalf("answer to a terminal-only request %+v", r)
	}
}

// An answer this process claimed but did not send, whose request changed
// meanwhile, is taken back with that reason, not left in doubt.
func TestAClaimedAnswerWhoseRequestChangedIsWithdrawn(t *testing.T) {
	s, f, q := claimedAnswer(t, "once")
	if held := must[bool](t)(s.AnswerHeld(ctx, effectOf(t, s, "k3"))); !held {
		t.Fatal("a fresh claim is not held")
	}
	f.read(t, 1, Reading{Requests: []RequestUpdate{{RunNative: "u1", Native: "q1", Question: "Delete everything?",
		ResponseMode: "live", State: "open", Action: actionFor(), Choices: choicesFor()}}})
	if held := must[bool](t)(s.AnswerHeld(ctx, effectOf(t, s, "k3"))); held {
		t.Fatal("a claim whose request changed is still held")
	}
	recordAnswer(t, s, AnswerNotSent, "request_changed")
	wantReceipt(t, s, "k3", "withdrawn", "request_changed")
	if state, owner := requestState(t, s, q); state != "open" || owner != "" {
		t.Fatalf("request %s by %q", state, owner)
	}
}
