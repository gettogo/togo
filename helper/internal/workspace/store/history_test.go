package store

import (
	"testing"

	"github.com/gettogo/togo/helper/internal/wire/workspace"
)

// A conversation says how far its history is read: loading, complete,
// partial, or unavailable with a reason, and may go back to loading; a reading without it keeps what was said,
// and one that says unavailable without a reason, or a reason without
// unavailable, is refused.
func TestConversationHistoryState(t *testing.T) {
	s, _ := openTest(t)
	recovered(t, s)
	put := func(history, reason string) error {
		return s.RecordReading(ctx, Reading{ConversationID: "c1", Conversation: &ConversationUpdate{ProjectID: "p", Title: "c1",
			Agent: "pi", Route: "terminal", Generation: "g1", Availability: "online", History: history, HistoryReason: reason}})
	}
	got := func() (string, string) {
		t.Helper()
		it, err := loadConversation(s.read, ctx, "c1")
		if err != nil {
			t.Fatal(err)
		}
		c := it.(*workspace.Conversation)
		return c.History, c.HistoryReason
	}
	for _, step := range []struct{ history, reason, want, wantReason string }{
		{"loading", "", "loading", ""},
		{"", "", "loading", ""},
		{"unavailable", "the file could not be read", "unavailable", "the file could not be read"},
		{"complete", "", "complete", ""},
		{"partial", "", "partial", ""},
		{"loading", "", "loading", ""},
	} {
		if err := put(step.history, step.reason); err != nil {
			t.Fatal(err)
		}
		if h, r := got(); h != step.want || r != step.wantReason {
			t.Fatalf("after %q: %q %q", step.history, h, r)
		}
	}
	for _, bad := range [][2]string{{"unavailable", ""}, {"complete", "why"}, {"partial", "why"}, {"partly", ""}} {
		if err := put(bad[0], bad[1]); err == nil {
			t.Fatalf("history %q with reason %q was taken", bad[0], bad[1])
		}
	}
}
