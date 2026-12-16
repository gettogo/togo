package store

import (
	"errors"
	"fmt"
	"testing"
)

func TestClaimWaitsForStartUpReconciliation(t *testing.T) {
	s, _ := openTest(t)
	seedConversation(t, s, "c1")
	send(t, s, "k1", "hello")
	_, err := s.Claim(ctx, ClaimRequest{EffectID: effectOf(t, s, "k1"), Mark: Mark{"transcript", "f1", 0}, Correlation: "x"})
	if !errors.Is(err, ErrNotRecovered) {
		t.Fatalf("got %v, want ErrNotRecovered", err)
	}
}

// The check for an open request happens in the claim. A request
// that opens after the work was selected still stops it.
func TestTheClaimChecksForAnOpenRequestItself(t *testing.T) {
	s, _ := openTest(t)
	recovered(t, s)
	seedConversation(t, s, "c1")
	f := newFeed(s, "c1")
	send(t, s, "k1", "hello")
	work := must[[]Work](t)(s.Select(ctx, 10))
	if len(work) != 1 {
		t.Fatalf("selected %d", len(work))
	}
	q := openRequest(t, f, "q1")
	f.read(t, 0, Reading{Runs: []RunUpdate{{Native: "u1", Phase: "completed", StartedAt: time1, EndedAt: time2}}})
	res := claim(t, s, work[0].EffectID, f, "hello")
	if res.Claimed || res.Reason != "request_pending" {
		t.Fatalf("claim %+v", res)
	}
	if r, _ := s.ReadReceipt(ctx, "k1"); r.BlockingRequestID != q {
		t.Fatalf("receipt does not name the request: %+v", r)
	}
}

// Held work never starves work that may go. The answer that
// would release the held prompts is chosen ahead of them.
func TestHeldWorkDoesNotStarveWorkThatMayGo(t *testing.T) {
	s, _ := openTest(t)
	recovered(t, s)
	seedConversation(t, s, "c1")
	q := openRequest(t, newFeed(s, "c1"), "q1")
	for i := range 20 {
		send(t, s, fmt.Sprintf("p%d", i), "later")
	}
	answer(t, s, "a1", q, "once")
	work := must[[]Work](t)(s.Select(ctx, 1))
	if len(work) != 1 || work[0].CommandID != "a1" {
		t.Fatalf("selected %+v, want the answer", work)
	}
}

// One slow conversation does not hold up another. Work in flight
// in one lane leaves the others free.
func TestASlowConversationDoesNotHoldUpAnother(t *testing.T) {
	s, _ := openTest(t)
	recovered(t, s)
	seedConversation(t, s, "c1")
	seedConversation(t, s, "c2")
	send(t, s, "k1", "slow one")
	send(t, s, "k2", "slow two")
	if !claim(t, s, effectOf(t, s, "k1"), newFeed(s, "c1"), "slow one").Claimed {
		t.Fatal("first claim failed")
	}
	must[Receipt](t)(s.Accept(ctx, "phone", "k3", Send{ConversationID: "c2", Generation: "g1", Mode: "queue", Content: &Content{Text: "fast"}}))
	work := must[[]Work](t)(s.Select(ctx, 10))
	if len(work) != 1 || work[0].CommandID != "k3" {
		t.Fatalf("selected %+v, want only the other conversation's prompt", work)
	}
}

// Heads are chosen per conversation before the limit. Fifty held
// prompts in one conversation, queued first, do not delay another.
func TestFiftyWaitingPromptsDoNotDelayAnotherConversation(t *testing.T) {
	s, _ := openTest(t)
	recovered(t, s)
	seedConversation(t, s, "c1")
	seedConversation(t, s, "c2")
	openRequest(t, newFeed(s, "c1"), "q1")
	for i := range 50 {
		send(t, s, fmt.Sprintf("p%d", i), "waiting")
	}
	must[Receipt](t)(s.Accept(ctx, "phone", "k2", Send{ConversationID: "c2", Generation: "g1", Mode: "queue", Content: &Content{Text: "go"}}))
	work := must[[]Work](t)(s.Select(ctx, 1))
	if len(work) != 1 || work[0].CommandID != "k2" {
		t.Fatalf("selected %+v, want c2's prompt", work)
	}
}

func TestPromptsInOneConversationGoInOrder(t *testing.T) {
	s, _ := openTest(t)
	recovered(t, s)
	seedConversation(t, s, "c1")
	f := newFeed(s, "c1")
	send(t, s, "k1", "one")
	send(t, s, "k2", "two")
	for _, want := range []string{"k1", "k2"} {
		work := must[[]Work](t)(s.Select(ctx, 10))
		if len(work) != 1 || work[0].CommandID != want {
			t.Fatalf("selected %+v, want %s", work, want)
		}
		claim(t, s, work[0].EffectID, f, work[0].Text)
		if err := s.RecordDispatch(ctx, work[0].EffectID, Sent); err != nil {
			t.Fatal(err)
		}
		if len(must[[]Work](t)(s.Select(ctx, 10))) != 0 {
			t.Fatal("a lane with work in flight was selected")
		}
		f.read(t, 10, Reading{Evidence: []Evidence{{Correlation: work[0].Text, Position: f.pos + 5}}})
	}
}

func TestDispatchOutcomes(t *testing.T) {
	s, _ := openTest(t)
	recovered(t, s)
	seedConversation(t, s, "c1")
	f := newFeed(s, "c1")

	send(t, s, "k1", "one")
	e := effectOf(t, s, "k1")
	claim(t, s, e, f, "one")
	must[struct{}](t)(struct{}{}, s.RecordDispatch(ctx, e, NotSent))
	if st := effectState(t, s, "k1"); st != "queued" {
		t.Fatalf("proven unsent: %s, want queued", st)
	}
	claim(t, s, e, f, "one")
	must[struct{}](t)(struct{}{}, s.RecordDispatch(ctx, e, Ambiguous))
	if st, reason := receipt(t, s, "k1"); st != "uncertain" || reason != "delivery_unknown" {
		t.Fatalf("ambiguous: %s %s", st, reason)
	}

	must[Receipt](t)(s.Accept(ctx, "phone", "k2", Send{ConversationID: "c1", Generation: "g1", Mode: "now", Content: &Content{Text: "now"}}))
	e = effectOf(t, s, "k2")
	claim(t, s, e, f, "now")
	must[struct{}](t)(struct{}{}, s.RecordDispatch(ctx, e, NotSent))
	if st, reason := receipt(t, s, "k2"); st != "withdrawn" || reason != "not_sent" {
		t.Fatalf("a now send that could not go: %s %s", st, reason)
	}
}

// After a restart a claim may or may not have been typed. It becomes
// uncertain and is never queued again.
func TestRecoverMakesEarlierClaimsUncertain(t *testing.T) {
	s, _ := openTest(t)
	recovered(t, s)
	seedConversation(t, s, "c1")
	r := send(t, s, "k1", "hello")
	claim(t, s, effectOf(t, s, "k1"), newFeed(s, "c1"), "hello")
	s = reopen(t, s)
	if n := must[int](t)(s.Recover(ctx)); n != 1 {
		t.Fatalf("recovered %d claims", n)
	}
	if st, reason := receipt(t, s, "k1"); st != "uncertain" || reason != "delivery_unknown" {
		t.Fatalf("after restart: %s %s", st, reason)
	}
	if messageState(t, s, r.MessageID) != "uncertain" {
		t.Fatal("message not marked uncertain")
	}
	if len(must[[]Work](t)(s.Select(ctx, 10))) != 0 {
		t.Fatal("uncertain work was selected again")
	}
}

// A claim is made against the generation the command was
// accepted for. A new agent process withdraws what was queued for the old.
func TestANewGenerationWithdrawsQueuedWorkAndUnsettlesClaims(t *testing.T) {
	s, _ := openTest(t)
	recovered(t, s)
	seedConversation(t, s, "c1")
	f := newFeed(s, "c1")
	send(t, s, "k1", "claimed")
	send(t, s, "k2", "queued")
	claim(t, s, effectOf(t, s, "k1"), f, "claimed")
	f.read(t, 0, Reading{Conversation: &ConversationUpdate{Generation: "g2"}})
	if st, reason := receipt(t, s, "k2"); st != "withdrawn" || reason != "generation_changed" {
		t.Fatalf("queued for the old process: %s %s", st, reason)
	}
	if st, _ := receipt(t, s, "k1"); st != "uncertain" {
		t.Fatalf("claimed for the old process: %s", st)
	}
}

// startRun makes u1 the active run of c1 and returns its ID and revision.
func startRun(t *testing.T, f *feed) (string, string) {
	t.Helper()
	f.read(t, 1, Reading{Runs: []RunUpdate{{Native: "u1", Phase: "running", StartedAt: time1}}})
	var id string
	var n int64
	if err := f.s.read.QueryRow(`SELECT id, rev FROM run WHERE native = 'u1'`).Scan(&id, &n); err != nil {
		t.Fatal(err)
	}
	return id, rev(n)
}

// A person presses stop most often while a prompt waits for proof. The
// stop goes at once; a second stop for the same run is not sent.
func TestAStopIsNotHeldBehindAPromptInFlight(t *testing.T) {
	s, _ := openTest(t)
	recovered(t, s)
	seedConversation(t, s, "c1")
	f := newFeed(s, "c1")
	run, runRev := startRun(t, f)
	must[Receipt](t)(s.Accept(ctx, "phone", "k1", Send{ConversationID: "c1", Generation: "g1", Mode: "now", Content: &Content{Text: "go"}}))
	if !claim(t, s, effectOf(t, s, "k1"), f, "go").Claimed {
		t.Fatal("prompt not claimed")
	}
	for _, k := range []string{"x1", "x2"} {
		must[Receipt](t)(s.Accept(ctx, "phone", k, Stop{ConversationID: "c1", Generation: "g1", RunID: run, RunRev: runRev}))
	}
	work := must[[]Work](t)(s.Select(ctx, 10))
	if len(work) != 1 || work[0].CommandID != "x1" {
		t.Fatalf("selected %+v, want the first stop", work)
	}
	if res := claim(t, s, work[0].EffectID, f, "stop"); !res.Claimed {
		t.Fatalf("stop claim %+v", res)
	}
	second := claim(t, s, effectOf(t, s, "x2"), f, "stop")
	if second.Claimed || !second.Withdrawn {
		t.Fatalf("second stop %+v", second)
	}
}

// An answer has its own evidence, the request it closes, so a prompt in
// flight does not hold it up.
func TestAnAnswerIsNotHeldBehindAPromptInFlight(t *testing.T) {
	s, _ := openTest(t)
	recovered(t, s)
	seedConversation(t, s, "c1")
	f := newFeed(s, "c1")
	claimSent(t, s, f, "k1", "go")
	q := openRequest(t, f, "q1")
	answer(t, s, "a1", q, "once")
	work := must[[]Work](t)(s.Select(ctx, 10))
	if len(work) != 1 || work[0].CommandID != "a1" {
		t.Fatalf("selected %+v, want the answer", work)
	}
	if res := claim(t, s, work[0].EffectID, f, "q1"); !res.Claimed {
		t.Fatalf("answer claim %+v", res)
	}
	send(t, s, "k2", "after")
	if len(must[[]Work](t)(s.Select(ctx, 10))) != 0 {
		t.Fatal("a prompt was selected while other work was in flight")
	}
}

func TestAQueuedPromptWaitsForTheRunAsBusy(t *testing.T) {
	s, _ := openTest(t)
	seedConversation(t, s, "c1")
	startRun(t, newFeed(s, "c1"))
	if r := send(t, s, "k1", "later"); r.HoldReason != "busy" || r.BlockingRequestID != "" {
		t.Fatalf("receipt %+v", r)
	}
}
