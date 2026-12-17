package store

import (
	"errors"
	"testing"
)

// put records a conversation of agent pi under a session, with a name
// when native is set.
func put(t *testing.T, s *Store, id, session, availability, native string) {
	t.Helper()
	if err := s.RecordReading(ctx, Reading{ConversationID: id, Conversation: &ConversationUpdate{ProjectID: "p", Title: id,
		Agent: "pi", Route: "terminal", Generation: "g1", Availability: availability, SessionID: session, Native: native}}); err != nil {
		t.Fatal(err)
	}
}

func onlineIn(t *testing.T, s *Store, session string) []string {
	t.Helper()
	var out []string
	for _, o := range must[[]Online](t)(s.OnlineOf(ctx, session)) {
		out = append(out, o.ID)
	}
	return out
}

func availabilityOf(t *testing.T, s *Store, id string) string {
	t.Helper()
	var a string
	if err := s.read.QueryRow(`SELECT availability FROM conversation WHERE id = ?`, id).Scan(&a); err != nil {
		t.Fatal(err)
	}
	return a
}

// A conversation coming online in a session takes the session's other
// one offline in the same write, its open request with it; other sessions
// keep theirs. No later write is needed for the one that left.
func TestAnArrivalLeavesTheSessionsOtherConversation(t *testing.T) {
	s, _ := openTest(t)
	recovered(t, s)
	put(t, s, "a", "s1", "online", "")
	q := openRequest(t, newFeed(s, "a"), "q1")
	put(t, s, "c", "s2", "online", "")
	put(t, s, "b", "s1", "online", "")
	if got := onlineIn(t, s, "s1"); len(got) != 1 || got[0] != "b" {
		t.Fatalf("s1 has %v online", got)
	}
	if got := onlineIn(t, s, "s2"); len(got) != 1 || got[0] != "c" {
		t.Fatalf("s2 has %v online", got)
	}
	if state, _ := requestState(t, s, q); state != "cancelled" {
		t.Fatalf("the question of the one that left is %s", state)
	}
	// Taken up in s2: s2's own goes, s1 is left with b.
	put(t, s, "b", "s2", "online", "")
	if one, two := onlineIn(t, s, "s1"), onlineIn(t, s, "s2"); len(one) != 0 || len(two) != 1 || two[0] != "b" {
		t.Fatalf("after b moved: s1 %v, s2 %v", one, two)
	}
	// A late word of s1 that b left it does not take b from s2.
	put(t, s, "b", "s1", "offline", "")
	if got := onlineIn(t, s, "s2"); len(got) != 1 || got[0] != "b" {
		t.Fatalf("a late offline of s1 took b from s2: %v", got)
	}
	// An update that does not say online makes nothing leave.
	if err := s.RecordReading(ctx, Reading{ConversationID: "c", Conversation: &ConversationUpdate{History: "complete"}}); err != nil {
		t.Fatal(err)
	}
	if got := onlineIn(t, s, "s2"); len(got) != 1 || got[0] != "b" {
		t.Fatalf("a history-only update moved s2: %v", got)
	}
}

// One that took a name while another of the name was live kept apart; once
// the other left, its next write with the name merges the two, also when
// nothing in memory says so.
func TestAPassedOverMergeIsMadeWhenTheOtherLeft(t *testing.T) {
	s, _ := openTest(t)
	recovered(t, s)
	put(t, s, "a", "s1", "online", "n")
	put(t, s, "x", "s2", "online", "n")
	if cur := must[string](t)(s.Current(ctx, "x")); cur != "x" {
		t.Fatalf("merged while both were live: %s", cur)
	}
	put(t, s, "b", "s1", "online", "")
	s = reopen(t, s)
	put(t, s, "x", "s2", "online", "n")
	if cur := must[string](t)(s.Current(ctx, "x")); cur != "a" {
		t.Fatalf("x goes by %s, want the older a", cur)
	}
	if got := onlineIn(t, s, "s2"); len(got) != 1 || got[0] != "a" {
		t.Fatalf("s2 has %v online", got)
	}
	if got := onlineIn(t, s, "s1"); len(got) != 1 || got[0] != "b" {
		t.Fatalf("s1 has %v online", got)
	}
}

// A record an older helper left with two online in a session has neither
// online after the migration, a history-only update on one of them makes
// nothing online, and the index refuses a second one as invalid input.
func TestOldDoublesSettleAndTheIndexHolds(t *testing.T) {
	opts, _ := testOptions(t.TempDir())
	all := migrations
	migrations = all[:7]
	defer func() { migrations = all }()
	old := must[*Store](t)(Open(ctx, opts))
	for _, row := range [][]string{{"d1", "s1"}, {"d2", "s1"}, {"e", "s2"}} {
		if _, err := old.db.Exec(`INSERT INTO conversation(id,project,title,agent,route,generation,availability,session,updated_at,rev)
			VALUES(?,'p','t','pi','terminal','g1','online',?,1000,1)`, row[0], row[1]); err != nil {
			t.Fatal(err)
		}
	}
	old.Close()
	migrations = all
	s := must[*Store](t)(Open(ctx, opts))
	defer s.Close()
	recovered(t, s)
	if a, b, e := availabilityOf(t, s, "d1"), availabilityOf(t, s, "d2"), availabilityOf(t, s, "e"); a != "unknown" || b != "unknown" || e != "online" {
		t.Fatalf("after the migration: d1 %s, d2 %s, e %s", a, b, e)
	}
	if err := s.RecordReading(ctx, Reading{ConversationID: "d1", Conversation: &ConversationUpdate{History: "complete"}}); err != nil {
		t.Fatal(err)
	}
	if got := onlineIn(t, s, "s1"); len(got) != 0 {
		t.Fatalf("a history-only update brought %v online", got)
	}
	err := s.write(ctx, func(tx *wtx) error {
		_, err := tx.exec(`UPDATE conversation SET availability = 'online' WHERE session = 's1'`)
		return err
	})
	if !errors.Is(err, ErrInvalid) {
		t.Fatalf("two online in a session: %v", err)
	}
}
