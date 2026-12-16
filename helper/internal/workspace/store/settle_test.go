package store

import (
	"fmt"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/wire/workspace"
)

// stopSent starts run u1, sends a stop for it and records it as sent.
func stopSent(t *testing.T, s *Store, f *feed) {
	t.Helper()
	run, runRev := startRun(t, f)
	must[Receipt](t)(s.Accept(ctx, "phone", "x1", Stop{ConversationID: "c1", Generation: "g1", RunID: run, RunRev: runRev}))
	if !claim(t, s, effectOf(t, s, "x1"), f, "stop").Claimed {
		t.Fatal("stop not claimed")
	}
	if err := s.RecordDispatch(ctx, effectOf(t, s, "x1"), Sent); err != nil {
		t.Fatal(err)
	}
}

func TestAStopIsProvenByItsRunStopping(t *testing.T) {
	s, _ := openTest(t)
	recovered(t, s)
	seedConversation(t, s, "c1")
	f := newFeed(s, "c1")
	stopSent(t, s, f)
	f.read(t, 1, Reading{Runs: []RunUpdate{{Native: "u1", Phase: "stopped", StartedAt: time1, EndedAt: time2}}})
	if st, _ := receipt(t, s, "x1"); st != "applied" {
		t.Fatalf("stop after its run stopped: %s", st)
	}
	send(t, s, "k1", "next")
	if len(must[[]Work](t)(s.Select(ctx, 10))) != 1 {
		t.Fatal("a settled stop still blocks prompts")
	}
}

// A run that ends on its own while the stop is out still settles the stop,
// and says so, so it never blocks the conversation.
func TestAStopSettlesWhenItsRunEndsAnotherWay(t *testing.T) {
	s, _ := openTest(t)
	recovered(t, s)
	seedConversation(t, s, "c1")
	f := newFeed(s, "c1")
	stopSent(t, s, f)
	f.read(t, 1, Reading{Runs: []RunUpdate{{Native: "u1", Phase: "completed", StartedAt: time1, EndedAt: time2}}})
	if st, reason := receipt(t, s, "x1"); st != "applied" || reason != reasonRunEnded {
		t.Fatalf("stop after its run completed: %s %s", st, reason)
	}
}

func TestAStartIsProvenByItsAgentAppearing(t *testing.T) {
	s, _ := openTest(t)
	recovered(t, s)
	r := must[Receipt](t)(s.Accept(ctx, "phone", "x1", Start{ProjectID: "p", Agent: "pi", Route: "terminal"}))
	f := newFeed(s, r.ConversationID)
	if !claim(t, s, effectOf(t, s, "x1"), f, "start").Claimed {
		t.Fatal("start not claimed")
	}
	s.RecordDispatch(ctx, effectOf(t, s, "x1"), Sent)
	f.read(t, 0, Reading{Conversation: &ConversationUpdate{Generation: "other", Availability: "online"}})
	if st, _ := receipt(t, s, "x1"); st == "applied" {
		t.Fatal("an agent under another binding proved the start")
	}
	r2 := must[Receipt](t)(s.Accept(ctx, "phone", "x2", Start{ProjectID: "p", Agent: "pi", Route: "terminal"}))
	f2 := newFeed(s, r2.ConversationID)
	claim(t, s, effectOf(t, s, "x2"), f2, "start")
	s.RecordDispatch(ctx, effectOf(t, s, "x2"), Sent)
	f2.read(t, 0, Reading{Conversation: &ConversationUpdate{Generation: r2.Generation, Availability: "online", SessionID: "s1"}})
	if st, _ := receipt(t, s, "x2"); st != "applied" {
		t.Fatalf("start after its agent appeared: %s", st)
	}
}

// A reply is credited only to the answer whose run, request and choice it
// names, and never against a closure of that request with another choice
// in the same reading.
func TestAReplyMustMatchRunRequestAndChoice(t *testing.T) {
	s, _ := openTest(t)
	recovered(t, s)
	seedConversation(t, s, "c1")
	f := newFeed(s, "c1")
	q := openRequest(t, f, "q1")
	answer(t, s, "k3", q, "once")
	claim(t, s, effectOf(t, s, "k3"), f, "allow")
	s.RecordDispatch(ctx, effectOf(t, s, "k3"), Sent)
	for _, ev := range []Evidence{
		{Correlation: "allow"},
		{Correlation: "allow", RunNative: "u1", RequestNative: "q1", ChoiceID: "deny"},
		{Correlation: "allow", RunNative: "u9", RequestNative: "q1", ChoiceID: "once"},
	} {
		ev.Position = f.pos + 3
		f.read(t, 10, Reading{Evidence: []Evidence{ev}})
		if st, _ := receipt(t, s, "k3"); st == "applied" {
			t.Fatalf("evidence %+v proved the answer", ev)
		}
	}
	f.read(t, 10, Reading{
		Evidence: []Evidence{{Correlation: "allow", Position: f.pos + 2, RunNative: "u1", RequestNative: "q1", ChoiceID: "once"}},
		Requests: []RequestUpdate{{RunNative: "u1", Native: "q1", State: "answered", ChoiceID: "deny", Position: f.pos + 5}},
	})
	if st, _ := receipt(t, s, "k3"); st == "applied" {
		t.Fatal("a reply was credited while the same reading closed the request with another choice")
	}
	if state, owner := requestState(t, s, q); state != "answered" || owner != "" {
		t.Fatalf("request %s by %q", state, owner)
	}
}

// When a run ends its requests end with it: queued answers are withdrawn
// and one already sent is settled, closed unknown, instead of blocking the
// lane.
func TestARunEndingClosesItsRequestsAndUnblocksTheLane(t *testing.T) {
	s, _ := openTest(t)
	recovered(t, s)
	seedConversation(t, s, "c1")
	f := newFeed(s, "c1")
	q := openRequest(t, f, "q1")
	answer(t, s, "k3", q, "once")
	claim(t, s, effectOf(t, s, "k3"), f, "q1")
	s.RecordDispatch(ctx, effectOf(t, s, "k3"), Sent)
	f.read(t, 1, Reading{Runs: []RunUpdate{{Native: "u1", Phase: "failed", StartedAt: time1, EndedAt: time2}}})
	if st, reason := receipt(t, s, "k3"); st != "settled" || reason != "closed_unknown" {
		t.Fatalf("answer to an ended run: %s %s", st, reason)
	}
	if state, _ := requestState(t, s, q); state != "cancelled" {
		t.Fatalf("request of an ended run: %s", state)
	}
	send(t, s, "k1", "next")
	if len(must[[]Work](t)(s.Select(ctx, 10))) != 1 {
		t.Fatal("the lane is still blocked")
	}
}

// A live answer goes only to the run that asked. A new run reusing the
// native request ID is another request.
func TestALiveAnswerForAnEndedRunIsNeverClaimed(t *testing.T) {
	s, _ := openTest(t)
	recovered(t, s)
	seedConversation(t, s, "c1")
	f := newFeed(s, "c1")
	q := openRequest(t, f, "q1")
	answer(t, s, "k3", q, "once")
	// The source reports the new run and its request before the old run's end.
	if _, err := s.db.Exec(`UPDATE conversation SET active_run = '' WHERE id = 'c1'`); err != nil {
		t.Fatal(err)
	}
	f.read(t, 1, Reading{
		Runs:     []RunUpdate{{Native: "u2", Phase: "waiting", StartedAt: time2}},
		Requests: []RequestUpdate{{RunNative: "u2", Native: "q1", Question: "Again?", ResponseMode: "live", State: "open", Action: actionFor(), Choices: choicesFor()}},
	})
	if res := claim(t, s, effectOf(t, s, "k3"), f, "q1"); res.Claimed {
		t.Fatal("a live answer was claimed for a run that is no longer active")
	}
}

func TestAnExpiredRequestCannotBeAnsweredOrClaimed(t *testing.T) {
	s, clock := openTest(t)
	recovered(t, s)
	seedConversation(t, s, "c1")
	f := newFeed(s, "c1")
	expires := clock.Now().Add(time.Minute).Format(time.RFC3339Nano)
	f.read(t, 1, Reading{
		Runs: []RunUpdate{{Native: "u1", Phase: "waiting", StartedAt: time1}},
		Requests: []RequestUpdate{{RunNative: "u1", Native: "q1", Question: "Run?", ResponseMode: "live", State: "open",
			ExpiresAt: expires, Action: actionFor(), Choices: choicesFor()}},
		Messages: nil,
	})
	var q string
	s.read.QueryRow(`SELECT id FROM request WHERE native = 'q1'`).Scan(&q)
	answer(t, s, "k3", q, "once")
	clock.Advance(2 * time.Minute)
	if res := claim(t, s, effectOf(t, s, "k3"), f, "q1"); res.Claimed || !res.Withdrawn {
		t.Fatalf("claim after expiry %+v", res)
	}
	f.read(t, 1, Reading{Requests: []RequestUpdate{{RunNative: "u1", Native: "q2", Question: "Run?", ResponseMode: "live",
		State: "open", ExpiresAt: expires, Action: actionFor(), Choices: []workspace.Choice{{ID: "once", Label: "Once"}}}}})
	var q2 string
	s.read.QueryRow(`SELECT id FROM request WHERE native = 'q2'`).Scan(&q2)
	if r := answer(t, s, "k4", q2, "once"); r.State != "refused" {
		t.Fatalf("answer after expiry %+v", r)
	}
}

// An answer acknowledged as the one that closed its request stays its
// owner, whatever closures of the request the record repeats.
func TestAnAcknowledgedOwnerSurvivesARepeatedClosure(t *testing.T) {
	s, _ := openTest(t)
	recovered(t, s)
	seedConversation(t, s, "c1")
	f := newFeed(s, "c1")
	q := openRequest(t, f, "q1")
	answer(t, s, "k3", q, "once")
	claim(t, s, effectOf(t, s, "k3"), f, "q1")
	f.read(t, 10, Reading{Evidence: []Evidence{{Correlation: "q1", Position: f.pos + 1, RunNative: "u1", RequestNative: "q1", ChoiceID: "once"}}})
	f.read(t, 10, closeWith(f, "q1", "once", f.pos+2))
	f.read(t, 10, closeWith(f, "q1", "deny", f.pos+2))
	if st, _ := receipt(t, s, "k3"); st != "applied" {
		t.Fatalf("acknowledged answer after the closures: %s", st)
	}
	if state, owner := requestState(t, s, q); state != "answered" || owner != "k3" {
		t.Fatalf("after a repeated closure: %s by %q", state, owner)
	}
}

// A request whose question, target or choices change gets a new revision:
// an answer to the old one is refused, and one not yet sent is withdrawn.
func TestAChangedRequestRefusesAnswersToTheOldOne(t *testing.T) {
	s, _ := openTest(t)
	recovered(t, s)
	seedConversation(t, s, "c1")
	f := newFeed(s, "c1")
	q := openRequest(t, f, "q1")
	var run string
	var oldRev int64
	s.read.QueryRow(`SELECT run, rev FROM request WHERE id = ?`, q).Scan(&run, &oldRev)
	answer(t, s, "k3", q, "once")
	changed := workspace.Action{Kind: "command", Target: "shop", Command: "rm -rf build"}
	f.read(t, 1, Reading{Requests: []RequestUpdate{{RunNative: "u1", Native: "q1", Question: "Run the tests?",
		ResponseMode: "live", State: "open", Action: changed, Choices: choicesFor()}}})
	if st, reason := receipt(t, s, "k3"); st != "withdrawn" || reason != reasonRequestChanged {
		t.Fatalf("queued answer to the old request: %s %s", st, reason)
	}
	r := must[Receipt](t)(s.Accept(ctx, "phone", "k4", Answer{ConversationID: "c1", Generation: "g1", RunID: run,
		RequestID: q, RequestRev: rev(oldRev), ChoiceID: "once"}))
	if r.State != "refused" || r.Reason != "conflict" {
		t.Fatalf("answer at the old revision: %+v", r)
	}
}

// A "now" send is never kept for later: a request that opens before it is
// claimed withdraws it, and closing the request does not bring it back.
func TestANowSendIsWithdrawnNotDeferred(t *testing.T) {
	s, _ := openTest(t)
	recovered(t, s)
	seedConversation(t, s, "c1")
	f := newFeed(s, "c1")
	must[Receipt](t)(s.Accept(ctx, "phone", "n1", Send{ConversationID: "c1", Generation: "g1", Mode: "now", Content: &Content{Text: "hello"}}))
	openRequest(t, f, "q1")
	if st, reason := receipt(t, s, "n1"); st != "withdrawn" || reason != "request_pending" {
		t.Fatalf("now send under a new request: %s %s", st, reason)
	}
	closed := closeWith(f, "q1", "deny", f.pos+2)
	closed.Runs = []RunUpdate{{Native: "u1", Phase: "completed", StartedAt: time1, EndedAt: time2}}
	f.read(t, 10, closed)
	if len(must[[]Work](t)(s.Select(ctx, 10))) != 0 {
		t.Fatal("a withdrawn now send came back")
	}
	claimSent(t, s, f, "k1", "busy")
	r := must[Receipt](t)(s.Accept(ctx, "phone", "n2", Send{ConversationID: "c1", Generation: "g1", Mode: "now", Content: &Content{Text: "x"}}))
	if r.State != "refused" || r.Reason != "busy" {
		t.Fatalf("now send behind input in flight: %+v", r)
	}
}

func TestARunIDReusedByANewGenerationIsANewRun(t *testing.T) {
	s, _ := openTest(t)
	recovered(t, s)
	seedConversation(t, s, "c1")
	f := newFeed(s, "c1")
	old, _ := startRun(t, f)
	f.read(t, 1, Reading{Conversation: &ConversationUpdate{Generation: "g2"},
		Runs: []RunUpdate{{Native: "u1", Phase: "running", StartedAt: time2}}})
	var active, generation string
	s.read.QueryRow(`SELECT c.active_run, r.generation FROM conversation c JOIN run r ON r.id = c.active_run`).Scan(&active, &generation)
	if active == old || generation != "g2" {
		t.Fatalf("active run %s of %s, old run %s", active, generation, old)
	}
}

// The conversation's actions follow its requests and runs, so every change
// to those gives the conversation a new revision in the same batch.
func TestDerivedConversationFieldsChangeItsRevision(t *testing.T) {
	s, _ := openTest(t)
	recovered(t, s)
	seedConversation(t, s, "c1")
	f := newFeed(s, "c1")
	q := openRequest(t, f, "q1")
	seen := map[string][]string{}
	for _, step := range []func(){
		func() { answer(t, s, "k3", q, "once") },
		func() {
			claim(t, s, effectOf(t, s, "k3"), f, "q1")
			s.RecordDispatch(ctx, effectOf(t, s, "k3"), Ambiguous)
		},
		func() { f.read(t, 10, closeWith(f, "q1", "once", f.pos+2)) },
		func() {
			f.read(t, 1, Reading{Runs: []RunUpdate{{Native: "u1", Phase: "completed", StartedAt: time1, EndedAt: time2}}})
		},
	} {
		before := must[string](t)(s.Head(ctx))
		step()
		page := must[workspace.Page](t)(s.Snapshot(ctx, SnapshotRequest{}))
		var conv *workspace.Conversation
		for _, it := range page.Items {
			if c, ok := it.(*workspace.Conversation); ok {
				conv = c
			}
		}
		if prev, ok := seen[conv.Rev]; ok && fmt.Sprint(prev) != fmt.Sprint(conv.Actions) {
			t.Fatalf("revision %s shows %v and %v", conv.Rev, prev, conv.Actions)
		}
		seen[conv.Rev] = conv.Actions
		ev := must[*workspace.Event](t)(s.Follow(ctx, FollowRequest{After: before}))
		found := false
		for _, it := range ev.Put {
			found = found || identity(it) == conv.Identity
		}
		if !found {
			t.Fatalf("the batch lacks conversation revision %s", conv.Rev)
		}
	}
}
