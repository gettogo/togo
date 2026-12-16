package store

import (
	"errors"
	"testing"
)

// Feeds belong to their conversation: the same feed name, file and
// position in two conversations are two observations.
func TestEvidenceAtTheSamePositionInTwoConversationsCountsForEach(t *testing.T) {
	s, _ := openTest(t)
	recovered(t, s)
	seedConversation(t, s, "c1")
	seedConversation(t, s, "c2")
	f1, f2 := newFeed(s, "c1"), newFeed(s, "c2")
	claimSent(t, s, f1, "k1", "abc")
	must[Receipt](t)(s.Accept(ctx, "phone", "k2", Send{ConversationID: "c2", Generation: "g1", Mode: "queue", Content: &Content{Text: "xyz"}}))
	claim(t, s, effectOf(t, s, "k2"), f2, "xyz")
	f1.read(t, 1, Reading{Evidence: []Evidence{{Correlation: "abc", Position: 1}}})
	f2.read(t, 1, Reading{Evidence: []Evidence{{Correlation: "xyz", Position: 1}}})
	for _, k := range []string{"k1", "k2"} {
		if st, _ := receipt(t, s, k); st != "applied" {
			t.Fatalf("%s: %s", k, st)
		}
	}
}

func TestASourceReadingIsCheckedAgainstWhatTheStoreExpects(t *testing.T) {
	s, _ := openTest(t)
	recovered(t, s)
	seedConversation(t, s, "c1")
	base := Reading{ConversationID: "c1", Feed: "transcript", Identity: "f1"}
	try := func(name string, mutate func(*Reading), want error) {
		t.Helper()
		r := base
		mutate(&r)
		if err := s.RecordReading(ctx, r); !errors.Is(err, want) {
			t.Fatalf("%s: got %v, want %v", name, err, want)
		}
	}
	try("first reading mid-file", func(r *Reading) { r.From, r.To = 5, 10 }, ErrStaleReading)
	try("evidence before From", func(r *Reading) {
		r.From, r.To = 0, 10
		r.Evidence = []Evidence{{Correlation: "x", Position: 0}}
	}, ErrInvalid)
	try("evidence after To", func(r *Reading) {
		r.From, r.To = 0, 10
		r.Evidence = []Evidence{{Correlation: "x", Position: 11}}
	}, ErrInvalid)
	try("first reading", func(r *Reading) { r.From, r.To = 0, 10 }, nil)
	try("new file without naming the old", func(r *Reading) { r.Identity, r.From, r.To = "f2", 0, 5 }, ErrStaleReading)
	try("new file naming another", func(r *Reading) { r.Identity, r.Replaces, r.From, r.To = "f2", "f0", 0, 5 }, ErrStaleReading)
	try("new file", func(r *Reading) { r.Identity, r.Replaces, r.From, r.To = "f2", "f1", 0, 5 }, nil)
	try("old file again", func(r *Reading) { r.From, r.To = 10, 20 }, ErrStaleReading)
}
