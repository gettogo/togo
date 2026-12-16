package store

import (
	"testing"

	"github.com/gettogo/togo/helper/internal/wire/workspace"
)

// sentAnswer opens q1, answers it with choice and leaves the answer sent
// but unproven.
func sentAnswer(t *testing.T, choice string) (*Store, *feed, string) {
	t.Helper()
	s, _ := openTest(t)
	recovered(t, s)
	seedConversation(t, s, "c1")
	f := newFeed(s, "c1")
	q := openRequest(t, f, "q1")
	answer(t, s, "k3", q, choice)
	if !claim(t, s, effectOf(t, s, "k3"), f, "ans").Claimed {
		t.Fatal("answer not claimed")
	}
	if err := s.RecordDispatch(ctx, effectOf(t, s, "k3"), Sent); err != nil {
		t.Fatal(err)
	}
	return s, f, q
}

func requestRecord(t *testing.T, s *Store, id string) workspace.Request {
	t.Helper()
	item, err := loadItem(s.read, ctx, kindRequest, id, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	return *item.(*workspace.Request)
}

func closure(state, decision, choice string) Reading {
	return Reading{Requests: []RequestUpdate{{RunNative: "u1", Native: "q1", State: state, Decision: decision, ChoiceID: choice}}}
}

func ack(f *feed, choice string) Reading {
	return Reading{Evidence: []Evidence{{Correlation: "ans", Position: f.pos + 2, RunNative: "u1", RequestNative: "q1", ChoiceID: choice}}}
}

func wantReceipt(t *testing.T, s *Store, id, state, reason string) {
	t.Helper()
	if st, why := receipt(t, s, id); st != state || why != reason {
		t.Fatalf("receipt %s is %s/%s, want %s/%s", id, st, why, state, reason)
	}
}

func wantOutcome(t *testing.T, s *Store, q string, want *workspace.Outcome) {
	t.Helper()
	got := requestRecord(t, s, q).Outcome
	if (got == nil) != (want == nil) || got != nil && *got != *want {
		t.Fatalf("outcome %+v, want %+v", got, want)
	}
}

// The record closing the request with the choice we sent settles the
// answer: the request is over, but nothing says this answer closed it.
func TestAClosureWithOurChoiceSettlesTheAnswerAsSent(t *testing.T) {
	s, f, q := sentAnswer(t, "once")
	f.read(t, 10, closure("answered", "allowed", "once"))
	wantReceipt(t, s, "k3", "settled", "closed_as_sent")
	if state, owner := requestState(t, s, q); state != "answered" || owner != "" {
		t.Fatalf("request %s credited to %q", state, owner)
	}
	wantOutcome(t, s, q, &workspace.Outcome{Decision: "allowed", ChoiceID: "once"})
}

// Another choice in the record settles the answer as closed otherwise, and
// the request says which choice won.
func TestAClosureWithAnotherChoiceSettlesTheAnswerOtherwise(t *testing.T) {
	s, f, q := sentAnswer(t, "once")
	f.read(t, 10, closure("answered", "denied", "deny"))
	wantReceipt(t, s, "k3", "settled", "closed_otherwise")
	wantOutcome(t, s, q, &workspace.Outcome{Decision: "denied", ChoiceID: "deny"})
}

// A closure that does not name a choice settles the answer as unknown. The
// request never takes the choice we sent, nor one read from its decision.
func TestAClosureWithoutAChoiceSettlesTheAnswerAsUnknown(t *testing.T) {
	s, f, q := sentAnswer(t, "once")
	f.read(t, 10, closure("answered", "allowed", ""))
	wantReceipt(t, s, "k3", "settled", "closed_unknown")
	wantOutcome(t, s, q, &workspace.Outcome{Decision: "allowed"})
}

// A choice the record names without a decision is still an answer.
func TestAChoiceWithoutADecisionIsAnAnswer(t *testing.T) {
	s, f, q := sentAnswer(t, "once")
	f.read(t, 10, closure("answered", "", "once"))
	wantReceipt(t, s, "k3", "settled", "closed_as_sent")
	wantOutcome(t, s, q, &workspace.Outcome{Decision: "answered", ChoiceID: "once"})
}

// When the record knows nothing, the request has no outcome at all.
func TestAClosureThatKnowsNothingLeavesNoOutcome(t *testing.T) {
	s, f, q := sentAnswer(t, "once")
	f.read(t, 10, closure("answered", "", ""))
	wantReceipt(t, s, "k3", "settled", "closed_unknown")
	wantOutcome(t, s, q, nil)
}

// Expired and cancelled stay states of their own: never answered, never an
// outcome, and an answer sent to them is settled, not left in doubt.
func TestExpiredAndCancelledStayTheirOwnStates(t *testing.T) {
	for _, state := range []string{"expired", "cancelled"} {
		t.Run(state, func(t *testing.T) {
			s, f, q := sentAnswer(t, "once")
			f.read(t, 10, closure(state, "", ""))
			wantReceipt(t, s, "k3", "settled", "closed_unknown")
			if got, _ := requestState(t, s, q); got != state {
				t.Fatalf("request %s, want %s", got, state)
			}
			wantOutcome(t, s, q, nil)
			// A late acknowledgement settles its own receipt only.
			f.read(t, 10, ack(f, "once"))
			wantReceipt(t, s, "k3", "applied", "")
			if got, _ := requestState(t, s, q); got != state {
				t.Fatalf("after the acknowledgement the request is %s, want %s", got, state)
			}
			wantOutcome(t, s, q, nil)
		})
	}
}

// A closure that names an outcome for a state other than answered is a
// fault of the source.
func TestOnlyAnAnsweredClosureCarriesAnOutcome(t *testing.T) {
	s, f, _ := sentAnswer(t, "once")
	for _, r := range []Reading{closure("expired", "", "once"), closure("cancelled", "denied", ""), closure("answered", "maybe", "")} {
		if err := f.try(10, r); err == nil {
			t.Fatalf("%+v was taken", r.Requests[0])
		}
	}
	wantReceipt(t, s, "k3", "accepted", "")
}

// An acknowledgement after a closure with our choice, or one that did not
// name a choice, makes the answer applied and names the choice.
func TestALateAcknowledgementUpgradesASettledAnswer(t *testing.T) {
	for _, c := range []struct{ decision, choice string }{{"allowed", "once"}, {"allowed", ""}, {"", ""}} {
		s, f, q := sentAnswer(t, "once")
		f.read(t, 10, closure("answered", c.decision, c.choice))
		f.read(t, 10, ack(f, "once"))
		wantReceipt(t, s, "k3", "applied", "")
		if state, owner := requestState(t, s, q); state != "answered" || owner != "k3" {
			t.Fatalf("request %s by %q", state, owner)
		}
		decision := c.decision
		if decision == "" {
			decision = "answered"
		}
		wantOutcome(t, s, q, &workspace.Outcome{Decision: decision, ChoiceID: "once"})
	}
}

// An acknowledgement does not change an outcome the record already gave
// another way.
func TestALateAcknowledgementDoesNotOverrideTheRecord(t *testing.T) {
	s, f, q := sentAnswer(t, "once")
	f.read(t, 10, closure("answered", "denied", "deny"))
	f.read(t, 10, ack(f, "once"))
	wantReceipt(t, s, "k3", "settled", "closed_otherwise")
	if state, owner := requestState(t, s, q); state != "answered" || owner != "" {
		t.Fatalf("request %s by %q", state, owner)
	}
	wantOutcome(t, s, q, &workspace.Outcome{Decision: "denied", ChoiceID: "deny"})
}

// An acknowledgement never counts for a newer revision of the request, nor
// does a closure of the newer revision say anything about our choice.
func TestAnAcknowledgementNeverCountsForANewerRevision(t *testing.T) {
	s, f, q := sentAnswer(t, "once")
	f.read(t, 1, Reading{Requests: []RequestUpdate{{RunNative: "u1", Native: "q1", Question: "Run the tests again?",
		ResponseMode: "live", State: "open", Action: actionFor(), Choices: choicesFor()}}})
	wantReceipt(t, s, "k3", "uncertain", "delivery_unknown")
	f.read(t, 10, ack(f, "once"))
	wantReceipt(t, s, "k3", "uncertain", "delivery_unknown")
	f.read(t, 10, closure("answered", "allowed", "once"))
	wantReceipt(t, s, "k3", "settled", "closed_unknown")
	f.read(t, 10, ack(f, "once"))
	wantReceipt(t, s, "k3", "settled", "closed_unknown")
	if _, owner := requestState(t, s, q); owner != "" {
		t.Fatalf("the newer revision was credited to %q", owner)
	}
}

// Nothing turns a settled answer back into doubt: not a restart, not a
// late report of the request as open.
func TestASettledAnswerNeverBecomesUncertain(t *testing.T) {
	s, f, q := sentAnswer(t, "once")
	f.read(t, 10, closure("answered", "allowed", "once"))
	s = reopen(t, s)
	f.s = s
	recovered(t, s)
	f.read(t, 1, Reading{Requests: []RequestUpdate{{RunNative: "u1", Native: "q1", Question: "Run the tests?",
		ResponseMode: "live", State: "open", Action: actionFor(), Choices: choicesFor()}}})
	wantReceipt(t, s, "k3", "settled", "closed_as_sent")
	if state, _ := requestState(t, s, q); state != "answered" {
		t.Fatalf("request %s", state)
	}
}

// An answer whose request is still open after it was sent stays uncertain
// and holds nothing back once the request closes.
func TestUncertainIsOnlyForARequestStillOpen(t *testing.T) {
	s, f, _ := sentAnswer(t, "once")
	s.RecordDispatch(ctx, effectOf(t, s, "k3"), Ambiguous)
	wantReceipt(t, s, "k3", "uncertain", "delivery_unknown")
	f.read(t, 10, closure("answered", "", ""))
	wantReceipt(t, s, "k3", "settled", "closed_unknown")
}
