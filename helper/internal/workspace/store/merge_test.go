package store

import (
	"testing"

	"github.com/gettogo/togo/helper/internal/wire/workspace"
)

func conversationRecord(t *testing.T, s *Store, id string) *workspace.Conversation {
	t.Helper()
	for page := (workspace.Page{}); ; {
		page = must[workspace.Page](t)(s.Snapshot(ctx, SnapshotRequest{Page: page.Next}))
		for _, it := range page.Items {
			if c, ok := it.(*workspace.Conversation); ok && c.ID == id {
				return c
			}
		}
		if page.Next == "" {
			t.Fatalf("conversation %s not in the snapshot", id)
		}
	}
}

// named seeds a conversation that its agent already named, as a helper
// that ran before would have left it.
func named(t *testing.T, s *Store, id, native, generation string) {
	t.Helper()
	if err := s.RecordReading(ctx, Reading{ConversationID: id, Conversation: &ConversationUpdate{ProjectID: "p",
		Title: "Earlier", Agent: "pi", Route: "terminal", Generation: generation, Availability: "ended",
		Native: native, Actions: allOffered}}); err != nil {
		t.Fatal(err)
	}
}

// The normal case: a conversation recorded before its agent named it takes
// the name and keeps its id.
func TestAConversationNamedLaterKeepsItsID(t *testing.T) {
	s, _ := openTest(t)
	recovered(t, s)
	seedConversation(t, s, "c1")
	f := newFeed(s, "c1")
	q := openRequest(t, f, "q1")
	f.read(t, 1, Reading{Conversation: &ConversationUpdate{Native: "real"}})
	if c := conversationRecord(t, s, "c1"); c.SupersededBy != "" || c.Availability != "online" {
		t.Fatalf("after naming %+v", c)
	}
	if state, _ := requestState(t, s, q); state != "open" {
		t.Fatalf("request after naming: %s", state)
	}
}

// A conversation named like an older one is merged into it in one
// transaction: the open request keeps its id, messages and queued work
// move, an unsent draft moves when the older one has none, and the newer
// conversation stays behind pointing at the older one.
func TestAConversationNamedLikeAnOlderOneIsMergedIntoIt(t *testing.T) {
	s, _ := openTest(t)
	recovered(t, s)
	named(t, s, "c0", "real", "g0")
	seedConversation(t, s, "c1")
	f := newFeed(s, "c1")
	q := openRequest(t, f, "q1")
	f.read(t, 1, Reading{Messages: []SourceMessage{{Key: "m1", Author: "agent", State: "complete", Body: "hi"}}})
	must[Receipt](t)(s.Accept(ctx, "phone", "d1", DraftPut{ConversationID: "c1", Generation: "g1", DraftRev: "1", Text: "typed words"}))
	queued := send(t, s, "k1", "queued for later")
	before := must[string](t)(s.Head(ctx))
	f.read(t, 1, Reading{Conversation: &ConversationUpdate{Native: "real"}})

	old := conversationRecord(t, s, "c1")
	won := conversationRecord(t, s, "c0")
	if old.SupersededBy != "c0" || len(old.Actions) != 0 || old.Availability != "ended" {
		t.Fatalf("the newer conversation after the merge %+v", old)
	}
	if won.Generation != "g1" || won.Availability != "online" || won.ActiveRunID == "" || len(won.Actions) == 0 {
		t.Fatalf("the older conversation did not take the live agent: %+v", won)
	}
	var conv, state string
	s.read.QueryRow(`SELECT conversation, state FROM request WHERE id = ?`, q).Scan(&conv, &state)
	if conv != "c0" || state != "open" {
		t.Fatalf("request %s in %s, want open in c0", state, conv)
	}
	var moved int
	s.read.QueryRow(`SELECT COUNT(*) FROM message WHERE conversation = 'c0'`).Scan(&moved)
	if moved != 2 {
		t.Fatalf("%d messages moved, want the entry and the queued prompt", moved)
	}
	var text string
	s.read.QueryRow(`SELECT text FROM draft WHERE conversation = 'c0'`).Scan(&text)
	if text != "typed words" {
		t.Fatalf("draft of the older conversation %q", text)
	}
	if r := must[Receipt](t)(s.ReadReceipt(ctx, "k1")); r.State != "accepted" || r.ConversationID != "c0" || r.MessageID != queued.MessageID {
		t.Fatalf("queued work after the merge %+v", r)
	}
	if work := must[[]Work](t)(s.Select(ctx, 10)); len(work) != 0 {
		// The prompt waits behind the open request, now in c0.
		t.Fatalf("selected %+v", work)
	}
	ev := must[*Event](t)(s.Follow(ctx, FollowRequest{After: before}))
	seen := map[string]bool{}
	for _, it := range ev.Put {
		seen[identity(it).Kind+"/"+identity(it).ID] = true
	}
	for _, k := range []string{"conversation/c0", "conversation/c1", "request/" + q, "receipt/k1", "draft/c0"} {
		if !seen[k] {
			t.Errorf("the merge batch lacks %s", k)
		}
	}
}

// After a merge, a command naming the old id is refused with the new id
// so the client can repeat it there; one accepted before keeps its receipt.
// Readings for the old id go to the new one.
func TestCommandsAndReadingsForAMergedConversation(t *testing.T) {
	s, _ := openTest(t)
	recovered(t, s)
	named(t, s, "c0", "real", "g0")
	seedConversation(t, s, "c1")
	f := newFeed(s, "c1")
	first := send(t, s, "k1", "go")
	f.read(t, 1, Reading{Conversation: &ConversationUpdate{Native: "real"}})
	r := must[Receipt](t)(s.Accept(ctx, "phone", "k2", Send{ConversationID: "c1", Generation: "g1", Mode: "queue", Content: &Content{Text: "x"}}))
	if r.State != "refused" || r.Reason != reasonMerged || r.ConversationID != "c1" || r.SupersededBy != "c0" {
		t.Fatalf("command to the old id %+v", r)
	}
	if again := send(t, s, "k1", "go"); again.State != "accepted" || again.MessageID != first.MessageID {
		t.Fatalf("retry of an accepted command %+v", again)
	}
	f.read(t, 1, Reading{Messages: []SourceMessage{{Key: "m2", Author: "agent", State: "complete", Body: "later"}}})
	var conv string
	s.read.QueryRow(`SELECT conversation FROM message WHERE source_key = 'm2'`).Scan(&conv)
	if conv != "c0" {
		t.Fatalf("a reading for the old id went to %q", conv)
	}
	if got := must[string](t)(s.Current(ctx, "c1")); got != "c0" {
		t.Fatalf("current id of c1 = %s", got)
	}
}

// Words typed in both conversations are both kept: the older keeps its
// draft and the newer keeps its own, under the record that stays behind.
func TestADraftInBothConversationsLosesNoWords(t *testing.T) {
	s, _ := openTest(t)
	recovered(t, s)
	named(t, s, "c0", "real", "g0")
	must[Receipt](t)(s.Accept(ctx, "phone", "d0", DraftPut{ConversationID: "c0", Generation: "g0", DraftRev: "1", Text: "older words"}))
	seedConversation(t, s, "c1")
	must[Receipt](t)(s.Accept(ctx, "phone", "d1", DraftPut{ConversationID: "c1", Generation: "g1", DraftRev: "1", Text: "newer words"}))
	newFeed(s, "c1").read(t, 1, Reading{Conversation: &ConversationUpdate{Native: "real"}})
	var older, newer string
	s.read.QueryRow(`SELECT text FROM draft WHERE conversation = 'c0'`).Scan(&older)
	s.read.QueryRow(`SELECT text FROM draft WHERE conversation = 'c1'`).Scan(&newer)
	if older != "older words" || newer != "newer words" {
		t.Fatalf("drafts after the merge: %q and %q", older, newer)
	}
}

// A resumed agent reads its old entries again: the copies stay with the
// record left behind, and the older conversation keeps one of each.
func TestEntriesTheOlderConversationHasStayBehind(t *testing.T) {
	s, _ := openTest(t)
	recovered(t, s)
	named(t, s, "c0", "real", "g0")
	(&feed{s: s, conversation: "c0", name: "old", file: "x"}).read(t, 1,
		Reading{Messages: []SourceMessage{{Key: "m1", Author: "agent", State: "complete", Body: "hi"}}})
	seedConversation(t, s, "c1")
	f := newFeed(s, "c1")
	f.read(t, 1, Reading{Messages: []SourceMessage{{Key: "m1", Author: "agent", State: "complete", Body: "hi"},
		{Key: "m2", Author: "agent", State: "complete", Body: "new"}}})
	f.read(t, 1, Reading{Conversation: &ConversationUpdate{Native: "real"}})
	var inOlder, behind int
	s.read.QueryRow(`SELECT COUNT(*) FROM message WHERE conversation = 'c0'`).Scan(&inOlder)
	s.read.QueryRow(`SELECT COUNT(*) FROM message WHERE conversation = 'c1'`).Scan(&behind)
	if inOlder != 2 || behind != 1 {
		t.Fatalf("%d messages in the older conversation, %d behind", inOlder, behind)
	}
}

// When the newer-named conversation is in fact the older one, it wins.
func TestTheOlderConversationWinsAMerge(t *testing.T) {
	s, _ := openTest(t)
	recovered(t, s)
	seedConversation(t, s, "c1")
	named(t, s, "c2", "real", "g0")
	newFeed(s, "c1").read(t, 1, Reading{Conversation: &ConversationUpdate{Native: "real"}})
	if c := conversationRecord(t, s, "c2"); c.SupersededBy != "c1" {
		t.Fatalf("the newer conversation %+v", c)
	}
	if c := conversationRecord(t, s, "c1"); c.SupersededBy != "" || c.Availability != "online" {
		t.Fatalf("the older conversation %+v", c)
	}
}
