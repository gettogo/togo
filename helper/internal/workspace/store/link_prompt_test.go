package store

import (
	"testing"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/wire/workspace"
)

func mappedPrompt(id string) SourceMessage {
	if id == "" {
		id = "agent-entry"
	}
	return SourceMessage{Key: "agent-entry", Author: "user", State: "complete", Item: &harness.Item{ID: id, Kind: harness.KindUser, At: time1, User: &harness.UserBody{Text: "hello", Source: "unknown"}}}
}

func TestLateProofTakesTheTranscriptPosition(t *testing.T) {
	for _, merge := range []bool{false, true} {
		s, _ := openTest(t)
		recovered(t, s)
		if merge {
			named(t, s, "c0", "real", "g0")
		}
		seedConversation(t, s, "c1")
		f := newFeed(s, "c1")
		claimSent(t, s, f, "k1", "hello")
		original := must[Receipt](t)(s.ReadReceipt(ctx, "k1")).MessageID
		first := must[workspace.Page](t)(s.History(ctx, HistoryRequest{ConversationID: "c1", Direction: "after"}))
		m := mappedPrompt("")
		m.RunNative = "run"
		f.read(t, 1, Reading{Runs: []RunUpdate{{Native: "run", Phase: "running", StartedAt: time1}}, Messages: []SourceMessage{{Key: "else", Author: "agent", State: "complete", Body: "before"}, m}})
		if merge {
			f.read(t, 1, Reading{Conversation: &ConversationUpdate{Native: "real"}})
			f.conversation = "c0"
		}
		history := func() workspace.Page {
			return must[workspace.Page](t)(s.History(ctx, HistoryRequest{ConversationID: f.conversation, Direction: "after"}))
		}
		before := history()
		if len(before.Items) != 3 {
			t.Fatal(len(before.Items))
		}
		row := before.Items[2].(*workspace.Message)
		if row.ID == original || row.RunID == "" {
			t.Fatal("missing independent transcript before proof")
		}
		r := must[Receipt](t)(s.Accept(ctx, "phone", "read", Advance{ConversationID: f.conversation, Generation: "g1", MessageID: row.ID}))
		if r.State != "applied" {
			t.Fatal(r.State)
		}
		f.read(t, 1, Reading{Evidence: []Evidence{{Correlation: "hello", Position: f.pos + 1, MessageKey: m.Key}}})
		if st, _ := receipt(t, s, "k1"); st != "applied" {
			t.Fatal(st)
		}
		after := history()
		if len(after.Items) != 2 {
			t.Fatal(len(after.Items))
		}
		got := after.Items[1].(*workspace.Message)
		if got.ID != original || got.Item == nil || got.RunID != row.RunID || got.Position != row.Position || got.State != "complete" || got.CommandID != "k1" {
			t.Fatal("lost transcript or command")
		}
		conv := conversationRecord(t, s, f.conversation)
		if conv.ReadThroughID != original || conv.LatestMessageID != original {
			t.Fatal("dangling message reference")
		}
		for _, cursor := range []string{first.Cursor, before.Cursor} {
			event := must[*workspace.Event](t)(s.Follow(ctx, FollowRequest{After: cursor}))
			if len(event.Remove) != 1 || event.Remove[0].ID != row.ID || event.Remove[0].Kind != "message" || event.Remove[0].Rev == "" {
				t.Fatal(event.Remove)
			}
			var found bool
			for _, put := range event.Put {
				if item, ok := put.(*workspace.Message); ok && item.ID == original && item.Position == row.Position {
					found = true
				}
			}
			if !found {
				t.Fatal("removal without replacement")
			}
		}
	}
}

func TestProofCannotTakeAnotherCommandsEntry(t *testing.T) {
	s, _ := openTest(t)
	recovered(t, s)
	seedConversation(t, s, "c1")
	f := newFeed(s, "c1")
	for _, command := range []string{"k1", "k2"} {
		claimSent(t, s, f, command, "hello")
		f.read(t, 1, Reading{Evidence: []Evidence{{Correlation: "hello", Position: f.pos + 1, MessageKey: "shared"}}})
	}
	if st, _ := receipt(t, s, "k1"); st != "applied" {
		t.Fatal(st)
	}
	if st, _ := receipt(t, s, "k2"); st != "uncertain" {
		t.Fatal(st)
	}
}

func projectionReading(op, id string) Reading {
	r := Reading{ConversationID: "c1", Feed: "transcript", Identity: "f1", From: 10, To: 20}
	if op == "projection" {
		r.Messages = []SourceMessage{mappedPrompt(id)}
	} else {
		r.From, r.To = 20, 30
		r.Evidence = []Evidence{{Correlation: "hello", Position: 25, MessageKey: "agent-entry"}}
	}
	return r
}

func checkProjectionCut(t *testing.T, s *Store, op, id string, committed bool) {
	t.Helper()
	var count, linked, position int
	err := s.read.QueryRow(`SELECT COUNT(*),COUNT(CASE WHEN source_key='agent-entry' AND id=? THEN 1 END) FROM message`, id).Scan(&count, &linked)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.read.QueryRow(`SELECT position FROM source WHERE feed='transcript'`).Scan(&position); err != nil {
		t.Fatal(err)
	}
	rows, want := 1, 10
	if op == "late-proof" {
		rows, want = 2, 20
	}
	if committed {
		rows, want = 1, want+10
	}
	state, _ := receipt(t, s, "k1")
	if count != rows || position != want || (linked == 1) != committed || (state == "applied") != (op == "late-proof" && committed) {
		t.Fatalf("%s committed=%v rows=%d, linked=%d, source=%d, receipt=%s", op, committed, count, linked, position, state)
	}
}

func TestFirstProjectionPlacesPromptAfterTheTurnItWaitedFor(t *testing.T) {
	for _, proofFirst := range []bool{false, true} {
		s, _ := openTest(t)
		recovered(t, s)
		seedConversation(t, s, "c1")
		f := newFeed(s, "c1")
		claimSent(t, s, f, "k1", "hello")
		id := must[Receipt](t)(s.ReadReceipt(ctx, "k1")).MessageID
		m := mappedPrompt(id)
		m.At = time1
		prove := func() {
			f.read(t, 1, Reading{Evidence: []Evidence{{Correlation: "hello", Position: f.pos + 1, MessageKey: m.Key}}})
		}
		if proofFirst {
			prove()
			m.Item.ID = m.Key
		}
		f.read(t, 1, Reading{Messages: []SourceMessage{
			{Key: "result", Author: "agent", State: "complete", Body: "result"},
			{Key: "notice", Author: "agent", State: "complete", Body: "notice"}, m,
		}})
		if conversationRecord(t, s, "c1").LatestMessageID != id {
			t.Fatal("latest is not the projected prompt", proofFirst)
		}
		if !proofFirst {
			prove()
		}
		f.read(t, 1, Reading{Messages: []SourceMessage{{Key: "reply", Author: "agent", State: "complete", Body: "reply"}}})
		f.read(t, 1, Reading{Messages: []SourceMessage{m}})
		page := must[workspace.Page](t)(s.History(ctx, HistoryRequest{ConversationID: "c1", Direction: "after"}))
		if len(page.Items) != 4 || page.Items[2].(*workspace.Message).ID != id || conversationRecord(t, s, "c1").LatestMessageID != page.Items[3].(*workspace.Message).ID {
			t.Fatal("prompt out of agent order", proofFirst)
		}
	}
}

func TestPhoneSpellingSurvivesTheTranscriptInEitherOrder(t *testing.T) {
	for _, proofFirst := range []bool{false, true} {
		s, _ := openTest(t)
		recovered(t, s)
		seedConversation(t, s, "c1")
		f := newFeed(s, "c1")
		const original = "hello "
		rec := send(t, s, "k1", original)
		e := effectOf(t, s, "k1")
		key := PromptCorrelation("hello")
		if !claim(t, s, e, f, key).Claimed {
			t.Fatal("unclaimed")
		}
		if err := s.RecordDispatch(ctx, e, Sent); err != nil {
			t.Fatal(err)
		}
		m := mappedPrompt("")
		prove := func() {
			f.read(t, 1, Reading{Evidence: []Evidence{{Correlation: key, Position: f.pos + 1, MessageKey: m.Key}}})
		}
		project := func() { f.read(t, 1, Reading{Messages: []SourceMessage{m}}) }
		if proofFirst {
			prove()
			project()
		} else {
			project()
			prove()
		}
		wantText := func(text string) {
			t.Helper()
			page := must[workspace.Page](t)(s.History(ctx, HistoryRequest{ConversationID: "c1", Direction: "after"}))
			if len(page.Items) != 1 {
				t.Fatal(len(page.Items))
			}
			msg := page.Items[0].(*workspace.Message)
			if msg.ID != rec.MessageID || msg.Item == nil || msg.Item.User == nil || msg.Item.User.Text != text {
				t.Fatal("wrong user text or message id", proofFirst)
			}
		}
		wantText(original)
		if m.Item.User.Text != "hello" {
			t.Fatal("changed source item")
		}
		project()
		wantText(original)
		m.Item.User.Text = "[redacted]"
		project()
		wantText("[redacted]")
	}
}
