package store

import (
	"errors"
	"testing"
)

// A departure takes a conversation offline only while it is online under
// the session that leaves it: one another session took up since keeps
// its session and stays online. A departure carries nothing else.
func TestADepartureLeavesOnlyItsOwnSession(t *testing.T) {
	s, _ := openTest(t)
	recovered(t, s)
	add := func(id, session string) {
		t.Helper()
		if err := s.RecordReading(ctx, Reading{ConversationID: id, Conversation: &ConversationUpdate{ProjectID: "p", Title: id,
			Agent: "pi", Route: "terminal", Generation: "g", Availability: "online", SessionID: session}}); err != nil {
			t.Fatal(err)
		}
	}
	depart := func(id, session string) error {
		return s.RecordReading(ctx, Reading{ConversationID: id, Conversation: &ConversationUpdate{SessionID: session, Departs: true}})
	}
	online := func(session string) []string {
		t.Helper()
		var out []string
		for _, o := range must[[]Online](t)(s.OnlineOf(ctx, session)) {
			out = append(out, o.ID)
		}
		return out
	}
	add("a", "s1")
	add("b", "s2")
	if err := depart("a", "s1"); err != nil {
		t.Fatal(err)
	}
	if got := online("s1"); len(got) != 0 {
		t.Fatalf("after leaving s1: %v online", got)
	}
	if err := depart("b", "s1"); err != nil {
		t.Fatal(err)
	}
	if got := online("s2"); len(got) != 1 || got[0] != "b" {
		t.Fatalf("a departure from s1 took s2's conversation: %v", got)
	}
	if err := depart("missing", "s1"); err != nil {
		t.Fatalf("a departure of a conversation never recorded: %v", err)
	}
	add("a", "s2")
	if err := depart("a", "s1"); err != nil {
		t.Fatal(err)
	}
	if got := online("s2"); len(got) != 2 {
		t.Fatalf("a late departure from s1 took a conversation s2 took up: %v", got)
	}
	if err := depart("a", ""); !errors.Is(err, ErrInvalid) {
		t.Fatalf("a departure from no session: %v", err)
	}
	err := s.RecordReading(ctx, Reading{ConversationID: "a", Conversation: &ConversationUpdate{SessionID: "s2", Departs: true},
		Runs: []RunUpdate{{Native: "r", Phase: "running"}}})
	if !errors.Is(err, ErrInvalid) {
		t.Fatalf("a departure carrying a run: %v", err)
	}
}
