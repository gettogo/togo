package rpc

import (
	"strings"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/wire/workspace"
	"github.com/gettogo/togo/helper/internal/workspace/store"
)

func TestReadPatchPinsTheRevisionAcrossEscapedPages(t *testing.T) {
	f := newFixture(t)
	f.conversation("c1")
	now := time.Now()
	ctx := t.Context()
	item := &harness.Item{ID: "step", Seq: 1, At: now, Kind: harness.KindTool, TurnID: "turn", Tool: &harness.ToolBody{CallID: "one", Name: "edit", Title: "Edit", Started: now, State: harness.StateOK, Files: []harness.FileChange{{Path: "file"}}}}
	if err := f.db.RecordReading(ctx, store.Reading{ConversationID: "c1", Feed: "transcript", Identity: "f-c1", To: 1,
		Runs:     []store.RunUpdate{{Native: "turn", StartedAt: now, EndedAt: now, Phase: "completed"}},
		Messages: []store.SourceMessage{{Key: "step", RunNative: "turn", Author: "agent", State: "complete", Item: item}},
	}); err != nil {
		t.Fatal(err)
	}
	files, err := f.db.ChangeFiles(ctx, store.ChangeRun{Conversation: "c1", Generation: "g-c1", Project: "p", Native: "turn"})
	if err != nil {
		t.Fatal(err)
	}
	save := func(text string) {
		t.Helper()
		if err := f.db.RecordChanges(ctx, files, strings.Repeat("b", 40), map[string]string{"file": text}); err != nil {
			t.Fatal(err)
		}
	}
	text := strings.Repeat("+"+strings.Repeat("<&é>", 48)+"\n", 5000)
	save(text)
	c := f.open(minFrame)
	var snap workspace.Page
	c.call("workspace.read", workspace.Read{View: "snapshot"}).ok(t, &snap)
	var read workspace.Read
	for _, it := range snap.Items {
		if change, ok := it.(*workspace.Change); ok {
			read = workspace.Read{View: "patch", ChangeID: change.ID, ChangeRev: change.Rev}
		}
	}
	if read.ChangeID == "" {
		t.Fatal("no change in snapshot")
	}
	var joined strings.Builder
	for {
		var part workspace.Page
		c.call("workspace.read", read).ok(t, &part)
		chunk := part.Items[0].(*workspace.Chunk)
		if chunk.Kind != "patch" || chunk.Text == "" {
			t.Fatal("missing patch bytes")
		}
		joined.WriteString(chunk.Text)
		if part.Next == "" {
			break
		}
		if part.Next == read.Page {
			t.Fatal("page did not advance")
		}
		read.Page = part.Next
	}
	if read.Page == "" || joined.String() != text {
		t.Fatalf("got %d of %d bytes", joined.Len(), len(text))
	}
	save("different")
	if why := c.call("workspace.read", read).conflict(); why != reasonPageExpired {
		t.Fatalf("old page: %q", why)
	}
}
