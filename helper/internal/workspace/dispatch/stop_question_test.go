package dispatch

import (
	"github.com/gettogo/togo/helper/internal/wire/workspace"
	"github.com/gettogo/togo/helper/internal/workspace/store"
	"github.com/gettogo/togo/helper/internal/workspace/terminal"
	"testing"
	"time"
)

// The question a person saw is over and the agent is in a run nobody has
// seen yet: a stop for the question presses no key in that run.
func TestAStopForAQuestionLeavesASuccessorAlone(t *testing.T) {
	r, f, s := serveRig(t)
	ctx := t.Context()
	b := r.bind.b
	b.Actions = map[string]terminal.Action{"send": {Available: true}, "stop": {Available: true}}
	b.ActiveRun = store.MadeUpRun("q1")
	f.set(b)
	waitForLane(t, s, "chat")
	err := r.db.RecordReading(ctx, store.Reading{ConversationID: "chat", Conversation: &store.ConversationUpdate{Actions: map[string]store.Offer{"send": {Available: true}, "stop": {Available: true}}}, Runs: []store.RunUpdate{{Native: b.ActiveRun, Phase: "waiting", StartedAt: time.Now()}}, Requests: []store.RequestUpdate{{RunNative: b.ActiveRun, Native: "q1", Question: "Continue?", ResponseMode: "live", State: "open", Action: workspace.Action{Kind: "question"}, Choices: []workspace.Choice{{ID: "y", Label: "Yes"}}}}})
	if err != nil {
		t.Fatal(err)
	}
	page, err := r.db.Snapshot(ctx, store.SnapshotRequest{})
	if err != nil {
		t.Fatal(err)
	}
	stop := store.Stop{ConversationID: "chat", Generation: "g"}
	for _, it := range page.Items {
		if row, ok := it.(*workspace.Run); ok {
			stop.RunID, stop.RunRev = row.ID, row.Rev
		}
	}
	if stop.RunID == "" {
		t.Fatal("no run")
	}
	b.ActiveRun = "successor"
	b.OpenRequests = nil
	b.Pending = 1
	f.set(b)
	got, err := s.Command(ctx, "owner", "stop", stop)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Term.KeysSent()) > 0 {
		t.Errorf("stop for old question on successor: %s keys=%v", got.State, r.Term.KeysSent())
	}
}
