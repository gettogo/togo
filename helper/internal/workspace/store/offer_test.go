package store

import (
	"slices"
	"testing"

	"github.com/gettogo/togo/helper/internal/wire/workspace"
)

func conversationActions(t *testing.T, s *Store, id string) []string {
	t.Helper()
	page := must[workspace.Page](t)(s.Snapshot(ctx, SnapshotRequest{}))
	for _, it := range page.Items {
		if c, ok := it.(*workspace.Conversation); ok && c.ID == id {
			return c.Actions
		}
	}
	t.Fatalf("conversation %s not in the snapshot", id)
	return nil
}

// The conversation offers exactly what its source declared it can do.
func TestAConversationOffersOnlyTheActionsItsSourceDeclared(t *testing.T) {
	s, _ := openTest(t)
	recovered(t, s)
	f := newFeed(s, "c1")
	cannot := "the adapter for pi cannot do this"
	f.read(t, 0, Reading{Conversation: &ConversationUpdate{ProjectID: "p", Title: "t", Agent: "pi", Route: "terminal",
		Generation: "g1", Availability: "online", Actions: map[string]Offer{
			"send": {Available: true}, "queue": {Reason: cannot}, "stop": {Reason: cannot}, "answer": {Reason: cannot}}}})
	if got := conversationActions(t, s, "c1"); !slices.Equal(got, []string{"send"}) {
		t.Fatalf("actions %v, want only send", got)
	}
	r := must[Receipt](t)(s.Accept(ctx, "phone", "k1", Send{ConversationID: "c1", Generation: "g1", Mode: "queue", Content: &Content{Text: "x"}}))
	if r.State != "refused" || r.Reason != cannot {
		t.Fatalf("queue where only send is offered: %+v", r)
	}
	if r := nowSend(t, s, "n1"); r.State != "accepted" {
		t.Fatalf("offered send: %+v", r)
	}
}

// Ending or going offline takes every action away, and a command for one
// is refused with a reason a person can read. A command accepted before
// keeps its receipt.
func TestAnEndedConversationOffersNothingAndRetriesKeepTheirReceipts(t *testing.T) {
	s, _ := openTest(t)
	recovered(t, s)
	seedConversation(t, s, "c1")
	f := newFeed(s, "c1")
	first := send(t, s, "k1", "go")
	for _, availability := range []string{"offline", "ended"} {
		f.read(t, 0, Reading{Conversation: &ConversationUpdate{Availability: availability}})
		if got := conversationActions(t, s, "c1"); len(got) != 0 {
			t.Fatalf("%s conversation offers %v", availability, got)
		}
		r := must[Receipt](t)(s.Accept(ctx, "phone", "k-"+availability, Send{ConversationID: "c1", Generation: "g1", Mode: "queue", Content: &Content{Text: "x"}}))
		if r.State != "refused" || r.Reason == "" || r.Reason == "conflict" {
			t.Fatalf("send to a %s conversation: %+v", availability, r)
		}
		if again := send(t, s, "k1", "go"); again.ID != first.ID || again.State == "refused" {
			t.Fatalf("retry of an accepted send: %+v", again)
		}
	}
	// A draft is the person's own and stays writable.
	if r := must[Receipt](t)(s.Accept(ctx, "phone", "d1", DraftPut{ConversationID: "c1", Generation: "g1", DraftRev: "1", Text: "later"})); r.State != "applied" {
		t.Fatalf("draft on an ended conversation: %+v", r)
	}
}

// A conversation no source has described offers nothing.
func TestAConversationWithoutDeclaredActionsOffersNothing(t *testing.T) {
	s, _ := openTest(t)
	recovered(t, s)
	r := must[Receipt](t)(s.Accept(ctx, "phone", "x1", Start{ProjectID: "p", Agent: "pi", Route: "terminal"}))
	if got := conversationActions(t, s, r.ConversationID); len(got) != 0 {
		t.Fatalf("a started conversation offers %v before its agent was seen", got)
	}
}

// Delivery can read back how far each source of a conversation was
// committed, which is current, and the same after a restart.
func TestSourcesReadBackTheirCommittedPositions(t *testing.T) {
	s, _ := openTest(t)
	recovered(t, s)
	seedConversation(t, s, "c1")
	old := &feed{s: s, conversation: "c1", name: "chat.a", file: "n#0"}
	old.read(t, 7, Reading{})
	cur := &feed{s: s, conversation: "c1", name: "chat.b", file: "n#0"}
	cur.read(t, 3, Reading{})
	cur.read(t, 2, Reading{})
	s = reopen(t, s)
	got := must[[]SourceState](t)(s.Sources(ctx, "c1"))
	want := []SourceState{{Feed: "chat.a", Identity: "n#0", Position: 7, Generation: "g1"},
		{Feed: "chat.b", Identity: "n#0", Position: 5, Current: true, Generation: "g1"}}
	if !slices.Equal(got, want) {
		t.Fatalf("sources %+v, want %+v", got, want)
	}
	// A new agent process makes no earlier source current.
	(&feed{s: s, conversation: "c1"}).read(t, 0, Reading{Conversation: &ConversationUpdate{Generation: "g2"}})
	for _, src := range must[[]SourceState](t)(s.Sources(ctx, "c1")) {
		if src.Current {
			t.Fatalf("%s is current after a new generation", src.Feed)
		}
	}
}

// Work queued before the agent ended is never handed out, and a claim of
// it withdraws it.
func TestQueuedWorkForAnEndedAgentIsNotDispatched(t *testing.T) {
	s, _ := openTest(t)
	recovered(t, s)
	seedConversation(t, s, "c1")
	f := newFeed(s, "c1")
	send(t, s, "k1", "go")
	f.read(t, 0, Reading{Conversation: &ConversationUpdate{Availability: "ended"}})
	if work := must[[]Work](t)(s.Select(ctx, 10)); len(work) != 0 {
		t.Fatalf("work for an ended agent was selected: %+v", work)
	}
	if res := claim(t, s, effectOf(t, s, "k1"), f, "go"); res.Claimed || !res.Withdrawn {
		t.Fatalf("claim for an ended agent: %+v", res)
	}
}

// A new agent process offers only what it declares itself, never what the
// one before it could do.
func TestANewAgentProcessInheritsNoOfferedActions(t *testing.T) {
	s, _ := openTest(t)
	recovered(t, s)
	seedConversation(t, s, "c1")
	newFeed(s, "c1").read(t, 0, Reading{Conversation: &ConversationUpdate{Generation: "g2", Availability: "online"}})
	if got := conversationActions(t, s, "c1"); len(got) != 0 {
		t.Fatalf("the new process offers %v before it declared anything", got)
	}
}

// Work queued while an action was offered is not claimed once the action
// is withdrawn; it waits, and goes if the action comes back.
func TestWorkWaitsWhileItsActionIsNotOffered(t *testing.T) {
	s, _ := openTest(t)
	recovered(t, s)
	seedConversation(t, s, "c1")
	f := newFeed(s, "c1")
	send(t, s, "k1", "go")
	f.read(t, 0, Reading{Conversation: &ConversationUpdate{Actions: map[string]Offer{"queue": {Reason: "unsupported"}}}})
	if res := claim(t, s, effectOf(t, s, "k1"), f, "go"); res.Claimed || res.Withdrawn {
		t.Fatalf("claim while queue is not offered %+v", res)
	}
	f.read(t, 0, Reading{Conversation: &ConversationUpdate{Actions: allOffered}})
	if !claim(t, s, effectOf(t, s, "k1"), f, "go").Claimed {
		t.Fatal("the work did not go once queue was offered again")
	}
}
