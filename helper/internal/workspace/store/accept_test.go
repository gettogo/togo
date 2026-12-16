package store

import (
	"errors"
	"testing"
)

func TestARepeatedCommandReturnsItsCurrentReceipt(t *testing.T) {
	s, _ := openTest(t)
	seedConversation(t, s, "c1")
	first := send(t, s, "k2", "Run the timeout test.")
	if first.State != "accepted" || first.MessageID == "" {
		t.Fatalf("first receipt %+v", first)
	}
	again := send(t, s, "k2", "Run the timeout test.")
	if again != first {
		t.Fatalf("repeat changed the receipt: %+v, then %+v", first, again)
	}
	var n int
	s.read.QueryRow(`SELECT COUNT(*) FROM effect`).Scan(&n)
	if n != 1 {
		t.Fatalf("%d effects for one command", n)
	}
}

// A command ID reused with another intent is a conflict. Nothing
// is written and the first receipt is left as it was.
func TestACommandIDReusedWithAnotherIntentIsAConflict(t *testing.T) {
	s, _ := openTest(t)
	seedConversation(t, s, "c1")
	first := send(t, s, "k6", "Check the retry limit.")
	headBefore, _ := s.Head(ctx)
	_, err := s.Accept(ctx, "phone", "k6", Send{ConversationID: "c1", Generation: "g1", Mode: "queue", Content: &Content{Text: "Other"}})
	if !errors.Is(err, ErrCommandReused) {
		t.Fatalf("got %v, want ErrCommandReused", err)
	}
	if headAfter, _ := s.Head(ctx); headAfter != headBefore {
		t.Fatal("a conflict wrote an event")
	}
	if got, _ := s.ReadReceipt(ctx, "k6"); got != first {
		t.Fatalf("original receipt changed: %+v", got)
	}
	// Another principal is another intent, even with the same words.
	_, err = s.Accept(ctx, "tablet", "k6", Send{ConversationID: "c1", Generation: "g1", Mode: "queue", Content: &Content{Text: "Check the retry limit."}})
	if !errors.Is(err, ErrCommandReused) {
		t.Fatalf("another principal: got %v, want ErrCommandReused", err)
	}
}

func TestARefusedCommandKeepsItsRefusal(t *testing.T) {
	s, _ := openTest(t)
	seedConversation(t, s, "c1")
	put := DraftPut{ConversationID: "c1", Generation: "g1", DraftRev: "7", Text: "Try the slow link."}
	r := must[Receipt](t)(s.Accept(ctx, "phone", "k1", put))
	if r.State != "refused" || r.Reason != "conflict" || r.CurrentRev != "1" {
		t.Fatalf("receipt %+v", r)
	}
	// The same command later gets the same answer, not a second try.
	must[Receipt](t)(s.Accept(ctx, "phone", "k0", DraftPut{ConversationID: "c1", Generation: "g1", DraftRev: "1", Text: "a"}))
	if again := must[Receipt](t)(s.Accept(ctx, "phone", "k1", put)); again != r {
		t.Fatalf("refusal changed: %+v", again)
	}
}

// A send names a draft revision and sends that revision's text.
// A send against an older revision is refused and the newer draft is kept.
func TestASendSendsTheDraftRevisionItNames(t *testing.T) {
	s, _ := openTest(t)
	seedConversation(t, s, "c1")
	must[Receipt](t)(s.Accept(ctx, "phone", "d1", DraftPut{ConversationID: "c1", Generation: "g1", DraftRev: "1", Text: "first words"}))
	must[Receipt](t)(s.Accept(ctx, "tablet", "d2", DraftPut{ConversationID: "c1", Generation: "g1", DraftRev: "2", Text: "second words"}))
	stale := must[Receipt](t)(s.Accept(ctx, "phone", "k1", Send{ConversationID: "c1", Generation: "g1", Mode: "queue", DraftRev: "2"}))
	if stale.State != "refused" || stale.Reason != "conflict" || stale.CurrentRev != "3" {
		t.Fatalf("stale send: %+v", stale)
	}
	var text string
	s.read.QueryRow(`SELECT text FROM draft WHERE conversation = 'c1'`).Scan(&text)
	if text != "second words" {
		t.Fatalf("draft after a refused send: %q", text)
	}
	ok := must[Receipt](t)(s.Accept(ctx, "phone", "k2", Send{ConversationID: "c1", Generation: "g1", Mode: "queue", DraftRev: "3"}))
	var body string
	s.read.QueryRow(`SELECT body FROM message WHERE id = ?`, ok.MessageID).Scan(&body)
	var draft string
	var draftRev int64
	s.read.QueryRow(`SELECT text, rev FROM draft WHERE conversation = 'c1'`).Scan(&draft, &draftRev)
	if ok.State != "accepted" || body != "second words" || draft != "" || draftRev != 4 {
		t.Fatalf("send: %+v body %q draft %q rev %d", ok, body, draft, draftRev)
	}
}

func TestOnlyOneAnswerOwnsARequest(t *testing.T) {
	s, _ := openTest(t)
	seedConversation(t, s, "c1")
	q := openRequest(t, newFeed(s, "c1"), "q1")
	first := answer(t, s, "k3", q, "once")
	second := answer(t, s, "k4", q, "deny")
	if first.State != "accepted" || second.State != "refused" || second.Reason != "already_claimed" {
		t.Fatalf("answers: %+v, %+v", first, second)
	}
	if state, owner := requestState(t, s, q); state != "claimed" || owner != "k3" {
		t.Fatalf("request %s owned by %s", state, owner)
	}
}

func TestAnAnswerToAnOldRevisionIsRefused(t *testing.T) {
	s, _ := openTest(t)
	seedConversation(t, s, "c1")
	q := openRequest(t, newFeed(s, "c1"), "q1")
	var run string
	s.read.QueryRow(`SELECT run FROM request WHERE id = ?`, q).Scan(&run)
	r := must[Receipt](t)(s.Accept(ctx, "phone", "k3", Answer{ConversationID: "c1", Generation: "g1", RunID: run,
		RequestID: q, RequestRev: "0", ChoiceID: "once"}))
	if r.State != "refused" || r.Reason != "conflict" {
		t.Fatalf("receipt %+v", r)
	}
}

// A queued prompt shows why it waits, and its receipt changes revision when
// it is held and again when it is released.
func TestAHeldPromptShowsItsHoldAndRelease(t *testing.T) {
	s, _ := openTest(t)
	seedConversation(t, s, "c1")
	f := newFeed(s, "c1")
	q := openRequest(t, f, "q2")
	r := send(t, s, "k6", "Check the retry limit.")
	if r.HoldReason != "request_pending" || r.BlockingRequestID != q {
		t.Fatalf("held receipt %+v", r)
	}
	f.read(t, 1, Reading{
		Requests: []RequestUpdate{{RunNative: "u1", Native: "q2", State: "cancelled"}},
		Runs:     []RunUpdate{{Native: "u1", Phase: "completed", StartedAt: time1, EndedAt: time2}},
	})
	released, _ := s.ReadReceipt(ctx, "k6")
	if released.HoldReason != "" || released.Rev == r.Rev {
		t.Fatalf("released receipt %+v (was rev %s)", released, r.Rev)
	}
}

func TestASendNowIsRefusedWhileARequestIsPending(t *testing.T) {
	s, _ := openTest(t)
	seedConversation(t, s, "c1")
	openRequest(t, newFeed(s, "c1"), "q1")
	r := must[Receipt](t)(s.Accept(ctx, "phone", "k1", Send{ConversationID: "c1", Generation: "g1", Mode: "now", Content: &Content{Text: "go"}}))
	if r.State != "refused" || r.Reason != "request_pending" {
		t.Fatalf("receipt %+v", r)
	}
}

func TestACommandForAnOldGenerationIsRefused(t *testing.T) {
	s, _ := openTest(t)
	seedConversation(t, s, "c1")
	r := must[Receipt](t)(s.Accept(ctx, "phone", "k1", Send{ConversationID: "c1", Generation: "g0", Mode: "queue", Content: &Content{Text: "x"}}))
	if r.State != "refused" || r.Reason != "generation_changed" || r.CurrentRev != "g1" {
		t.Fatalf("receipt %+v", r)
	}
}

func TestTheReadMarkerOnlyMovesForward(t *testing.T) {
	s, _ := openTest(t)
	seedConversation(t, s, "c1")
	a := send(t, s, "k1", "one").MessageID
	b := send(t, s, "k2", "two").MessageID
	must[Receipt](t)(s.Accept(ctx, "phone", "r1", Advance{ConversationID: "c1", Generation: "g1", MessageID: b}))
	must[Receipt](t)(s.Accept(ctx, "tablet", "r2", Advance{ConversationID: "c1", Generation: "g1", MessageID: a}))
	var through string
	s.read.QueryRow(`SELECT read_through FROM conversation WHERE id = 'c1'`).Scan(&through)
	if through != b {
		t.Fatalf("read through %s, want %s", through, b)
	}
}

func TestStartCreatesAConversationWaitingForItsAgent(t *testing.T) {
	s, _ := openTest(t)
	r := must[Receipt](t)(s.Accept(ctx, "phone", "x1", Start{ProjectID: "p", Agent: "pi", Route: "terminal"}))
	if r.State != "accepted" || r.ConversationID == "" || r.Generation == "" {
		t.Fatalf("receipt %+v", r)
	}
	var availability string
	s.read.QueryRow(`SELECT availability FROM conversation WHERE id = ?`, r.ConversationID).Scan(&availability)
	if availability != "unknown" {
		t.Fatalf("availability %q", availability)
	}
}

func TestReplayOfAnOlderTerminalReceiptDoesNotClaimAgentIntake(t *testing.T) {
	s, _ := openTest(t)
	recovered(t, s)
	seedConversation(t, s, "c1")
	first := send(t, s, "terminal", "/help")
	// Reproduce the old completion, including its stored effect.
	if _, err := s.db.Exec("UPDATE effect SET state='applied' WHERE command='terminal'"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec("UPDATE command SET state='applied', reason='sent' WHERE id='terminal'"); err != nil {
		t.Fatal(err)
	}
	again := send(t, s, "terminal", "/help")
	if again.State != "settled" || again.Reason != "sent_only" || again.MessageID != first.MessageID {
		t.Fatal(again)
	}
	if work, err := s.Select(ctx, 1); err != nil || len(work) != 0 {
		t.Fatal(work, err)
	}
}
