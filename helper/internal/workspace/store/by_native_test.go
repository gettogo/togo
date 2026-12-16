package store

import "testing"

// A conversation is found again by its agent's name: this session's own
// first, else one no live agent serves, as naming would merge into; one
// another live session serves is not this session's.
func TestConversationByNative(t *testing.T) {
	s, _ := openTest(t)
	recovered(t, s)
	add := func(id, session, availability, native string) {
		t.Helper()
		if err := s.RecordReading(ctx, Reading{ConversationID: id, Conversation: &ConversationUpdate{ProjectID: "p", Title: id,
			Agent: "pi", Route: "terminal", Generation: "g", Availability: availability, SessionID: session, Native: native}}); err != nil {
			t.Fatal(err)
		}
	}
	add("live-other", "s2", "online", "n1")
	if _, err := s.ConversationByNative(ctx, "pi", "n1", "s1"); err != ErrNotFound {
		t.Fatalf("another live session's conversation: %v", err)
	}
	add("left", "s3", "ended", "n1")
	if id, err := s.ConversationByNative(ctx, "pi", "n1", "s1"); err != nil || id != "left" {
		t.Fatalf("one nobody serves: %q %v", id, err)
	}
	add("mine", "s1", "online", "n2")
	if id, err := s.ConversationByNative(ctx, "pi", "n2", "s1"); err != nil || id != "mine" {
		t.Fatalf("this session's own: %q %v", id, err)
	}
	if _, err := s.ConversationByNative(ctx, "codex", "n2", "s1"); err != ErrNotFound {
		t.Fatalf("another agent's name: %v", err)
	}
	if _, _, err := s.UnnamedShown(ctx, "s1"); err != ErrNotFound {
		t.Fatalf("no unnamed one yet: %v", err)
	}
	add("unnamed-gone", "s1", "offline", "")
	add("unnamed", "s1", "online", "")
	add("unnamed-other", "s2", "online", "")
	if id, _, err := s.UnnamedShown(ctx, "s1"); err != nil || id != "unnamed" {
		t.Fatalf("the unnamed one shown: %q %v", id, err)
	}
	if n, err := s.NativeOf(ctx, "mine"); err != nil || n != "n2" {
		t.Fatalf("name of a named one: %q %v", n, err)
	}
	if n, err := s.NativeOf(ctx, "unnamed"); err != nil || n != "" {
		t.Fatalf("name of an unnamed one: %q %v", n, err)
	}
	if _, err := s.NativeOf(ctx, "missing"); err != ErrNotFound {
		t.Fatalf("name of a missing one: %v", err)
	}
}
