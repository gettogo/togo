package store

import (
	"fmt"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/wire/workspace"
)

// The open requests of a session's conversations are read back by their
// state, however far back in the history each was asked, with their run,
// their agent's names and the approval a question stands for; closed ones
// and another session's are not.
func TestOpenRequestsOfASession(t *testing.T) {
	s, _ := openTest(t)
	recovered(t, s)
	conv := func(id, session string) *feed {
		t.Helper()
		if err := s.RecordReading(ctx, Reading{ConversationID: id, Conversation: &ConversationUpdate{ProjectID: "p", Title: id,
			Agent: "codex", Route: "terminal", Generation: "g1", Availability: "online", SessionID: session}}); err != nil {
			t.Fatal(err)
		}
		return newFeed(s, id)
	}
	ask := func(f *feed, native, state string, linked string) {
		t.Helper()
		q := &harness.QuestionBody{Questions: []harness.Question{{Prompt: "Which?"}}, RequestID: linked}
		f.read(t, 1, Reading{
			Runs: []RunUpdate{{Native: "t1", Phase: "waiting", StartedAt: time.Unix(1, 0)}},
			Requests: []RequestUpdate{{RunNative: "t1", Native: native, Question: "Which?", ResponseMode: "live", State: "open",
				Action: workspace.Action{Kind: "question"}, Choices: []workspace.Choice{{ID: "a", Label: "A"}}}},
			Messages: []SourceMessage{{Key: native, Author: "agent", RunNative: "t1", RequestNative: native, State: "complete",
				Item: &harness.Item{ID: native, Kind: harness.KindQuestion, Question: q}}},
		})
		if state != "open" {
			f.read(t, 0, Reading{Requests: []RequestUpdate{{RunNative: "t1", Native: native, Question: "Which?", ResponseMode: "live",
				State: state, Action: workspace.Action{Kind: "question"}, Choices: []workspace.Choice{{ID: "a", Label: "A"}}}}})
		}
	}
	mine := conv("c1", "s1")
	ask(mine, "q-old", "open", "rq_1")
	var later []SourceMessage
	for i := 0; i < 2500; i++ {
		later = append(later, SourceMessage{Key: fmt.Sprint("m", i), Author: "agent", State: "complete", Body: "later"})
	}
	mine.read(t, int64(len(later)), Reading{Messages: later})
	ask(mine, "q-done", "cancelled", "")
	ask(conv("c2", "s2"), "q-other", "open", "")
	got, err := s.OpenRequests(ctx, "s1")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Fatalf("open requests %+v", got)
	}
	o := got[0]
	if o.ConversationID != "c1" || o.Native != "q-old" || o.RunNative != "t1" || o.Generation != "g1" || o.Question != "Which?" ||
		o.Action.Kind != "question" || len(o.Choices) != 1 || o.Linked != "rq_1" || o.ID == "" {
		t.Fatalf("open request %+v", o)
	}
}
