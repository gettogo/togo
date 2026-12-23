package store

import "testing"

func TestUnconfirmedRetryLeavesTheSameWordsFreeForANewPrompt(t *testing.T) {
	s, f, original := uncertainSend(t)
	const text = "Check the retry limit."
	retry := effectOf(t, s, "k7")
	if !claim(t, s, retry, f, text).Claimed {
		t.Fatal("retry not claimed")
	}
	// A single line could be either attempt at the original message.
	f.read(t, 1, Reading{Evidence: []Evidence{{Correlation: text, Position: 1}}})
	if err := s.RecordDispatch(ctx, retry, Ambiguous); err != nil {
		t.Fatal(err)
	}
	if !must[bool](t)(s.LeaveUnconfirmed(ctx, retry)) {
		t.Fatal("the retry was no longer in doubt")
	}

	claimSent(t, s, f, "fresh", text)
	f.read(t, 1, Reading{Evidence: []Evidence{{Correlation: text, Position: 2}}})
	if got := effectState(t, s, "fresh"); got != "applied" {
		t.Fatalf("fresh prompt stayed %s after its own record arrived", got)
	}
	if got := messageState(t, s, original.MessageID); got != "uncertain" {
		t.Fatalf("original message became %s", got)
	}
}

func TestQuietDoesNotChangeAPersonsPendingDecision(t *testing.T) {
	for _, decision := range []string{"arrived", "send_again"} {
		t.Run(decision, func(t *testing.T) {
			s, _ := openTest(t)
			recovered(t, s)
			seedConversation(t, s, "c1")
			f := newFeed(s, "c1")
			claimSent(t, s, f, "first", "Check again")
			s = reopen(t, s)
			recovered(t, s)
			before := must[Receipt](t)(s.ReadReceipt(ctx, "first"))
			if before.State != "uncertain" || before.Reason == "" {
				t.Fatal(before)
			}
			if !must[bool](t)(s.LeaveUnconfirmed(ctx, effectOf(t, s, "first"))) {
				t.Fatal("the prompt did not leave the lane")
			}
			if got := must[Receipt](t)(s.ReadReceipt(ctx, "first")); got != before {
				t.Fatalf("quiet changed the receipt: %+v -> %+v", before, got)
			}
			r := must[Receipt](t)(s.Accept(ctx, "phone", "decide", Resolve{ConversationID: "c1", Generation: "g1",
				OriginalCommandID: "first", ReceiptRev: before.Rev, Decision: decision}))
			if r.State == "refused" || must[Receipt](t)(s.ReadReceipt(ctx, "first")).Resolution != decision {
				t.Fatalf("resolution using the receipt already shown: %+v", r)
			}
		})
	}
}
