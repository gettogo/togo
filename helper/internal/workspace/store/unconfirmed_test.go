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
