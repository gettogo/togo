package store

import (
	"errors"
	"github.com/gettogo/togo/helper/internal/harness"
	"testing"
)

// claimSent accepts, claims and dispatches a prompt and returns its effect.
func claimSent(t *testing.T, s *Store, f *feed, command, text string) string {
	t.Helper()
	send(t, s, command, text)
	e := effectOf(t, s, command)
	if res := claim(t, s, e, f, text); !res.Claimed {
		t.Fatalf("claim of %s: %+v", command, res)
	}
	if err := s.RecordDispatch(ctx, e, Sent); err != nil {
		t.Fatal(err)
	}
	return e
}

func closeWith(f *feed, native, choice string, at int64) Reading {
	return Reading{Requests: []RequestUpdate{{RunNative: "u1", Native: native, State: "answered", ChoiceID: choice, Position: at}}}
}

// An answer left in doubt by a crash is settled by the record closing
// the exact request it answered, and the prompt that request held is
// released. The closure names our choice, which does not prove it was ours.
func TestAnAnswerInDoubtAfterACrashIsSettledByItsRequest(t *testing.T) {
	s, _ := openTest(t)
	recovered(t, s)
	seedConversation(t, s, "c1")
	f := newFeed(s, "c1")
	q := openRequest(t, f, "q1")
	answer(t, s, "k3", q, "once")
	held := send(t, s, "k9", "after the answer")
	if !claim(t, s, effectOf(t, s, "k3"), f, "q1").Claimed {
		t.Fatal("answer not claimed")
	}
	s = reopen(t, s)
	f.s = s
	recovered(t, s)
	if st, _ := receipt(t, s, "k3"); st != "uncertain" {
		t.Fatalf("after the crash: %s", st)
	}
	f.read(t, 10, closeWith(f, "q1", "once", f.pos+3))
	if st, reason := receipt(t, s, "k3"); st != "settled" || reason != "closed_as_sent" {
		t.Fatalf("after the closure: %s %s", st, reason)
	}
	if state, owner := requestState(t, s, q); state != "answered" || owner != "" {
		t.Fatalf("request %s by %q", state, owner)
	}
	if r, _ := s.ReadReceipt(ctx, "k9"); r.HoldReason == "request_pending" || r.MessageID != held.MessageID {
		t.Fatalf("prompt still held: %+v", r)
	}
}

// A different choice closes the request without crediting ours, and the
// answer is settled as closed otherwise, not left in doubt.
func TestAnAnswerIsProvenOnlyByItsOwnChoice(t *testing.T) {
	s, _ := openTest(t)
	recovered(t, s)
	seedConversation(t, s, "c1")
	f := newFeed(s, "c1")
	q := openRequest(t, f, "q1")
	answer(t, s, "k3", q, "once")
	claim(t, s, effectOf(t, s, "k3"), f, "q1")
	s.RecordDispatch(ctx, effectOf(t, s, "k3"), Ambiguous)
	f.read(t, 10, closeWith(f, "q1", "deny", f.pos+3))
	if st, reason := receipt(t, s, "k3"); st != "settled" || reason != "closed_otherwise" {
		t.Fatalf("another choice closed the request: %s %s", st, reason)
	}
	if state, owner := requestState(t, s, q); state != "answered" || owner != "" {
		t.Fatalf("request %s credited to %q", state, owner)
	}
}

// Request IDs are only unique within a run. The same native ID in
// another run is another request, and its closure proves nothing here.
func TestRequestIDsAreOnlyUniqueWithinARun(t *testing.T) {
	s, _ := openTest(t)
	recovered(t, s)
	seedConversation(t, s, "c1")
	f := newFeed(s, "c1")
	q := openRequest(t, f, "q1")
	answer(t, s, "k3", q, "once")
	claim(t, s, effectOf(t, s, "k3"), f, "q1")
	f.read(t, 1, Reading{
		Runs:     []RunUpdate{{Native: "u2", Phase: "waiting", StartedAt: time2}},
		Requests: []RequestUpdate{{RunNative: "u2", Native: "q1", Question: "Again?", ResponseMode: "live", State: "open", Action: actionFor(), Choices: choicesFor()}},
	})
	var n int
	s.read.QueryRow(`SELECT COUNT(*) FROM request WHERE native = 'q1'`).Scan(&n)
	if n != 2 {
		t.Fatalf("%d requests named q1, want one per run", n)
	}
	f.read(t, 10, Reading{Requests: []RequestUpdate{{RunNative: "u2", Native: "q1", State: "answered", ChoiceID: "once", Position: f.pos + 3}}})
	if st, _ := receipt(t, s, "k3"); st == "applied" {
		t.Fatal("the other run's request proved this answer")
	}
	if state, _ := requestState(t, s, q); state != "claimed" {
		t.Fatalf("this run's request is %s", state)
	}
}

// Evidence that fits two sends settles neither.
func TestEvidenceThatFitsTwoSendsSettlesNeither(t *testing.T) {
	s, _ := openTest(t)
	recovered(t, s)
	seedConversation(t, s, "c1")
	seedConversation(t, s, "c2")
	f := newFeed(s, "c1")
	claimSent(t, s, f, "k1", "yes")
	s.RecordDispatch(ctx, effectOf(t, s, "k1"), Ambiguous)
	// Release the queue deliberately. The person's decision is not
	// agent proof, so either attempt can still explain a later line.
	first := must[Receipt](t)(s.ReadReceipt(ctx, "k1"))
	decision := must[Receipt](t)(s.Accept(ctx, "phone", "arrived", Resolve{
		ConversationID: "c1", Generation: "g1", OriginalCommandID: "k1", ReceiptRev: first.Rev, Decision: "arrived"}))
	if decision.State != "applied" {
		t.Fatal(decision)
	}
	claimSent(t, s, f, "k2", "yes")
	f.read(t, 10, Reading{Evidence: []Evidence{{Correlation: "yes", Position: f.pos + 5}}})
	for _, k := range []string{"k1", "k2"} {
		if st, _ := receipt(t, s, k); st == "applied" {
			t.Fatalf("%s was settled by evidence that fits both", k)
		}
	}
	// A later line that only the second send can explain settles it alone.
	f.read(t, 10, Reading{Evidence: []Evidence{{Correlation: "yes", Position: f.pos + 5}}})
	if st, _ := receipt(t, s, "k1"); st == "applied" {
		t.Fatal("evidence after both claims credited the first")
	}
}

func TestEvidenceBeforeTheClaimMarkProvesNothing(t *testing.T) {
	s, _ := openTest(t)
	recovered(t, s)
	seedConversation(t, s, "c1")
	f := newFeed(s, "c1")
	f.pos = 100
	claimSent(t, s, f, "k1", "hello")
	f.pos = 0
	f.file = "f1"
	if err := f.try(100, Reading{Evidence: []Evidence{{Correlation: "hello", Position: 50}}}); err != nil {
		t.Fatal(err)
	}
	if st, _ := receipt(t, s, "k1"); st == "applied" {
		t.Fatal("older input was credited to a newer send")
	}
}

func TestAReadingMustContinueTheRecordedPosition(t *testing.T) {
	s, _ := openTest(t)
	recovered(t, s)
	seedConversation(t, s, "c1")
	f := newFeed(s, "c1")
	f.read(t, 10, Reading{})
	f.pos = 4
	if err := f.try(10, Reading{Messages: []SourceMessage{{Key: "m", Author: "agent", State: "complete", Body: "x"}}}); !errors.Is(err, ErrStaleReading) {
		t.Fatalf("got %v, want ErrStaleReading", err)
	}
	var n int
	s.read.QueryRow(`SELECT COUNT(*) FROM message`).Scan(&n)
	if n != 0 {
		t.Fatal("a stale reading wrote a message")
	}
}

// uncertainSend leaves k6 uncertain after a crash and asks to send it again
// as k7.
func uncertainSend(t *testing.T) (*Store, *feed, Receipt) {
	s, _ := openTest(t)
	recovered(t, s)
	seedConversation(t, s, "c1")
	f := newFeed(s, "c1")
	claimSent(t, s, f, "k6", "Check the retry limit.")
	s = reopen(t, s)
	f.s = s
	recovered(t, s)
	r := must[Receipt](t)(s.ReadReceipt(ctx, "k6"))
	again := must[Receipt](t)(s.Accept(ctx, "phone", "k7", Resolve{ConversationID: "c1", Generation: "g1",
		OriginalCommandID: "k6", ReceiptRev: r.Rev, Decision: "send_again"}))
	if again.State != "accepted" || again.OriginalCommandID != "k6" || again.MessageID != r.MessageID {
		t.Fatalf("send again: %+v", again)
	}
	return s, f, r
}

// Late proof that is unique withdraws a retry nobody has claimed
// and completes the original message, in one transaction and one batch.
func TestLateProofWithdrawsAnUnclaimedRetryAndCompletesTheMessage(t *testing.T) {
	s, f, original := uncertainSend(t)
	before := must[string](t)(s.Head(ctx))
	f.read(t, 10, Reading{Evidence: []Evidence{{Correlation: "Check the retry limit.", Position: f.pos + 5}}})
	k6, _ := s.ReadReceipt(ctx, "k6")
	k7, _ := s.ReadReceipt(ctx, "k7")
	if k6.State != "applied" || k6.Resolution != "send_again" || k6.ResolutionCommandID != "k7" {
		t.Fatalf("original %+v", k6)
	}
	if k7.State != "withdrawn" || k7.Reason != "original_applied" {
		t.Fatalf("retry %+v", k7)
	}
	if st := messageState(t, s, original.MessageID); st != "complete" {
		t.Fatalf("message %s", st)
	}
	ev := must[*Event](t)(s.Follow(ctx, FollowRequest{After: before}))
	kinds := map[string]int{}
	for _, item := range ev.Put {
		kinds[identity(item).Kind]++
	}
	if kinds["receipt"] != 2 || kinds["message"] != 1 {
		t.Fatalf("batch holds %v", kinds)
	}
}

// When the retry may already have been typed, the original is applied and
// the retry is a possible duplicate, settled later by its own evidence.
func TestLateProofAfterTheRetryWasClaimedFlagsAPossibleDuplicate(t *testing.T) {
	s, f, _ := uncertainSend(t)
	proofAt := f.pos + 2
	claim(t, s, effectOf(t, s, "k7"), &feed{s: s, conversation: "c1", name: f.name, file: f.file, pos: f.pos + 5}, "Check the retry limit.")
	f.read(t, 10, Reading{Evidence: []Evidence{{Correlation: "Check the retry limit.", Position: proofAt}}})
	k6, _ := s.ReadReceipt(ctx, "k6")
	k7, _ := s.ReadReceipt(ctx, "k7")
	if k6.State != "applied" || k7.State != "uncertain" || k7.Reason != "possible_duplicate" {
		t.Fatalf("original %+v, retry %+v", k6, k7)
	}
}

func TestResolveComparesTheReceiptRevision(t *testing.T) {
	s, _, original := uncertainSend(t)
	late := must[Receipt](t)(s.Accept(ctx, "tablet", "k8", Resolve{ConversationID: "c1", Generation: "g1",
		OriginalCommandID: "k6", ReceiptRev: original.Rev, Decision: "arrived"}))
	current, _ := s.ReadReceipt(ctx, "k6")
	if late.State != "refused" || late.Reason != "conflict" || late.CurrentRev != current.Rev {
		t.Fatalf("late resolution %+v", late)
	}
}

// The person's word is kept apart from proof: the answer stays uncertain
// and carries the resolution.
func TestArrivedIsRecordedApartFromProof(t *testing.T) {
	s, _ := openTest(t)
	recovered(t, s)
	seedConversation(t, s, "c1")
	f := newFeed(s, "c1")
	q := openRequest(t, f, "q1")
	answer(t, s, "k3", q, "once")
	claim(t, s, effectOf(t, s, "k3"), f, "q1")
	s.RecordDispatch(ctx, effectOf(t, s, "k3"), Ambiguous)
	r := must[Receipt](t)(s.ReadReceipt(ctx, "k3"))
	var run string
	var n int64
	s.read.QueryRow(`SELECT run, rev FROM request WHERE id = ?`, q).Scan(&run, &n)
	res := must[Receipt](t)(s.Accept(ctx, "phone", "k5", Resolve{ConversationID: "c1", Generation: "g1", OriginalCommandID: "k3",
		ReceiptRev: r.Rev, Decision: "arrived", RunID: run, RequestID: q, RequestRev: rev(n), ChoiceID: "once"}))
	k3 := must[Receipt](t)(s.ReadReceipt(ctx, "k3"))
	if res.State != "applied" || k3.State != "uncertain" || k3.Resolution != "arrived" || k3.ResolutionCommandID != "k5" {
		t.Fatalf("resolution %+v, original %+v", res, k3)
	}
	again := must[Receipt](t)(s.Accept(ctx, "phone", "k6", Resolve{ConversationID: "c1", Generation: "g1", OriginalCommandID: "k3",
		ReceiptRev: k3.Rev, Decision: "send_again", RunID: run, RequestID: q, RequestRev: rev(n), ChoiceID: "once"}))
	if again.State != "refused" {
		t.Fatalf("a second decision was accepted: %+v", again)
	}
}

func TestAnAnswerIsNeverSentAgainWithoutProofItWasNotTaken(t *testing.T) {
	s, _ := openTest(t)
	recovered(t, s)
	seedConversation(t, s, "c1")
	f := newFeed(s, "c1")
	q := openRequest(t, f, "q1")
	answer(t, s, "k3", q, "once")
	claim(t, s, effectOf(t, s, "k3"), f, "q1")
	s.RecordDispatch(ctx, effectOf(t, s, "k3"), Ambiguous)
	r := must[Receipt](t)(s.ReadReceipt(ctx, "k3"))
	var run string
	var n int64
	s.read.QueryRow(`SELECT run, rev FROM request WHERE id = ?`, q).Scan(&run, &n)
	res := must[Receipt](t)(s.Accept(ctx, "phone", "k4", Resolve{ConversationID: "c1", Generation: "g1", OriginalCommandID: "k3",
		ReceiptRev: r.Rev, Decision: "send_again", RunID: run, RequestID: q, RequestRev: rev(n), ChoiceID: "once"}))
	if res.State != "refused" || res.Reason != "unsafe_retry" {
		t.Fatalf("answer retry %+v", res)
	}
}

func TestATranscriptCopyOfAProvenPromptReplacesOurs(t *testing.T) {
	s, _ := openTest(t)
	recovered(t, s)
	seedConversation(t, s, "c1")
	f := newFeed(s, "c1")
	claimSent(t, s, f, "k1", "hello")
	f.read(t, 10, Reading{
		Evidence: []Evidence{{Correlation: "hello", Position: f.pos + 2, MessageKey: "line-7"}},
		Messages: []SourceMessage{{Key: "line-7", Author: "user", State: "complete", Body: "hello"}},
	})
	var n int
	s.read.QueryRow(`SELECT COUNT(*) FROM message`).Scan(&n)
	if n != 1 {
		t.Fatalf("%d messages, want the one prompt", n)
	}
}

// A question answered by a reply is settled by the transcript line that
// shows the reply, and that closes the question too, even after a crash.
func TestAReplyProvenAfterACrashAnswersItsQuestion(t *testing.T) {
	s, _ := openTest(t)
	recovered(t, s)
	seedConversation(t, s, "c1")
	f := newFeed(s, "c1")
	f.read(t, 1, Reading{
		Runs: []RunUpdate{{Native: "u1", Phase: "waiting", StartedAt: time1}},
		Requests: []RequestUpdate{{RunNative: "u1", Native: "q1", Question: "Which branch?", ResponseMode: "message",
			State: "open", Action: actionFor(), Choices: choicesFor()}},
	})
	var q string
	s.read.QueryRow(`SELECT id FROM request WHERE native = 'q1'`).Scan(&q)
	answer(t, s, "k3", q, "once")
	claim(t, s, effectOf(t, s, "k3"), f, "reply:once")
	s = reopen(t, s)
	f.s = s
	recovered(t, s)
	f.read(t, 10, Reading{Evidence: []Evidence{{Correlation: "reply:once", Position: f.pos + 4,
		RunNative: "u1", RequestNative: "q1", ChoiceID: "once"}}})
	if st, _ := receipt(t, s, "k3"); st != "applied" {
		t.Fatalf("reply after proof: %s", st)
	}
	if state, owner := requestState(t, s, q); state != "answered" || owner != "k3" {
		t.Fatalf("question %s by %q", state, owner)
	}
}

func TestProjectedPromptIsOneRowBeforeItIsProven(t *testing.T) {
	s, _ := openTest(t)
	recovered(t, s)
	seedConversation(t, s, "c1")
	f := newFeed(s, "c1")
	claimSent(t, s, f, "k1", "hello")
	r, err := s.ReadReceipt(ctx, "k1")
	if err != nil || r.MessageID == "" {
		t.Fatal(err)
	}
	f.read(t, 1, Reading{Messages: []SourceMessage{
		{Key: "agent-a", Author: "user", State: "complete", Item: &harness.Item{ID: r.MessageID, Kind: harness.KindUser, At: time1, User: &harness.UserBody{Text: "hello", Source: "phone"}}},
		{Key: "desk-b", Author: "user", State: "complete", Body: "hello"},
	}})
	if st, _ := receipt(t, s, "k1"); st != "accepted" {
		t.Fatal("a projection settled the prompt", st)
	}
	var projected string
	if err := s.read.QueryRow(`SELECT id FROM message WHERE source_key='agent-a'`).Scan(&projected); err != nil || projected != r.MessageID {
		t.Fatal("lost original prompt id", err)
	}
	f.read(t, 1, Reading{Evidence: []Evidence{{Correlation: "hello", Position: f.pos + 1, MessageKey: "agent-a"}}})
	if st, _ := receipt(t, s, "k1"); st != "applied" {
		t.Fatal(st)
	}
	var n int
	if err := s.read.QueryRow(`SELECT COUNT(*) FROM message`).Scan(&n); err != nil || n != 2 {
		t.Fatal("the desk copy must remain separate", n, err)
	}
}

// The same words were sent before and proven. They are sent again, but
// the agent never got them. The file is replaced and replays the old
// line: a line from before the send must not prove it.
func TestProbeOldLineMustNotProveANewSend(t *testing.T) {
	s, _ := openTest(t)
	recovered(t, s)
	seedConversation(t, s, "c1")
	f := newFeed(s, "c1")
	claimSent(t, s, f, "k1", "hello")
	if err := f.try(12, Reading{Evidence: []Evidence{{Correlation: "hello", Position: f.pos + 5}}}); err != nil {
		t.Fatal(err)
	}
	claimSent(t, s, f, "k2", "hello")
	f.file, f.pos = "f2", 0
	if err := f.try(12, Reading{Replaces: "f1", Evidence: []Evidence{{Correlation: "hello", Position: 5}}}); err != nil {
		t.Fatal(err)
	}
	if st, why := receipt(t, s, "k2"); st == "applied" {
		t.Fatalf("a line from before the send proved it: %s (%s)", st, why)
	}
}
