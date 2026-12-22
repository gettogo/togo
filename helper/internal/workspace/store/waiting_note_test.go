package store

import (
	"testing"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/wire/workspace"
)

// The waiting note comes and goes without a trace: a follower is told it is
// gone, who read as far as it has read what came before, a reply to it
// replies to nothing, and the conversation keeps its place among others.
func TestTheWaitingNoteLeavesNothingBehind(t *testing.T) {
	s, _ := openTest(t)
	recovered(t, s)
	seedConversation(t, s, "c1")
	f := newFeed(s, "c1")
	f.read(t, 1, Reading{Messages: []SourceMessage{{Key: "a", Author: "agent", State: "complete", Body: "before", At: time1}}})
	conv := func() *workspace.Conversation {
		return must[workspace.Item](t)(loadItem(s.read, ctx, kindConversation, "c1", 1<<20)).(*workspace.Conversation)
	}
	say := func(n *WaitingNote) {
		if err := s.RecordReading(ctx, Reading{ConversationID: "c1", Conversation: &ConversationUpdate{Waiting: n}}); err != nil {
			t.Fatal(err)
		}
	}
	before := conv()
	it := &harness.Item{Kind: harness.KindNotice, Seq: 1, At: time1.AddDate(1, 0, 0), Notice: &harness.NoticeBody{Level: "warning", Code: harness.NoticeFallback, Text: "waiting"}}
	say(&WaitingNote{Item: it})
	say(&WaitingNote{Item: it})
	say(nil)
	shown := conv()
	if shown.LatestMessageID == before.LatestMessageID || !shown.UpdatedAt.Equal(before.UpdatedAt) {
		t.Fatalf("with the note: latest %s, updated %v; before %s, %v", shown.LatestMessageID, shown.UpdatedAt, before.LatestMessageID, before.UpdatedAt)
	}
	if r := must[Receipt](t)(s.Accept(ctx, "phone", "read", Advance{ConversationID: "c1", Generation: "g1", MessageID: shown.LatestMessageID})); r.State != "applied" {
		t.Fatal(r.State)
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE draft SET reply_to = ? WHERE conversation = 'c1'`, shown.LatestMessageID); err != nil {
		t.Fatal(err)
	}
	head := must[string](t)(s.Head(ctx))
	say(&WaitingNote{})
	say(&WaitingNote{})
	after := conv()
	if after.LatestMessageID != before.LatestMessageID || after.ReadThroughID != before.LatestMessageID || !after.UpdatedAt.Equal(before.UpdatedAt) {
		t.Fatalf("after the note: %+v, before %+v", after, before)
	}
	if d := must[workspace.Item](t)(loadItem(s.read, ctx, kindDraft, "c1", 1<<20)).(*workspace.Draft); d.ReplyTo != "" {
		t.Fatalf("the draft still replies to %s", d.ReplyTo)
	}
	ev, err := s.Follow(ctx, FollowRequest{After: head})
	if err != nil || ev == nil {
		t.Fatalf("follow: %v %v", ev, err)
	}
	gone := false
	for _, d := range ev.Remove {
		gone = gone || d.Kind == kindMessage && d.ID == shown.LatestMessageID
	}
	if !gone {
		t.Fatalf("a follower is not told the note is gone: %+v", ev.Remove)
	}
}
