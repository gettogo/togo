package store

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/wire/workspace"
)

func changeSource(t *testing.T, s *Store, names ...string) ChangeFiles {
	t.Helper()
	seedConversation(t, s, "c")
	tool := &harness.ToolBody{State: harness.StateOK}
	for _, name := range names {
		tool.Files = append(tool.Files, harness.FileChange{Path: name})
	}
	now := time.Now()
	newFeed(s, "c").read(t, 1, Reading{
		Runs:     []RunUpdate{{Native: "turn", Phase: "completed", StartedAt: now, EndedAt: now}},
		Messages: []SourceMessage{{Key: "step", Author: "agent", State: "complete", RunNative: "turn", Item: &harness.Item{ID: "step", Kind: harness.KindTool, Tool: tool}}},
	})
	return must[ChangeFiles](t)(s.ChangeFiles(ctx, ChangeRun{Conversation: "c", Project: "p", Generation: "g1", Native: "turn"}))
}

func snapshotChanges(t *testing.T, s *Store) []*workspace.Change {
	t.Helper()
	var changes []*workspace.Change
	req := SnapshotRequest{MaxBytes: 1}
	for {
		page := must[workspace.Page](t)(s.Snapshot(ctx, req))
		for _, item := range page.Items {
			if c, ok := item.(*workspace.Change); ok {
				changes = append(changes, c)
			}
		}
		if page.Next == "" {
			return changes
		}
		req.Page = page.Next
	}
}

func TestPatchPagesBelongToOneRevisionAndGeneration(t *testing.T) {
	s, _ := openTest(t)
	f := changeSource(t, s, "file", "file")
	base := strings.Repeat("a", 40)
	save := func(text string) {
		t.Helper()
		if err := s.RecordChanges(ctx, f, base, map[string]string{"file": text, "extra": "not mentioned"}); err != nil {
			t.Fatal(err)
		}
	}
	after := must[string](t)(s.Head(ctx))
	save("α🚀z")
	changes := snapshotChanges(t, s)
	if len(changes) != 1 {
		t.Fatalf("got %d changes", len(changes))
	}
	c := changes[0]
	if c.Path != "file" || c.Base != base || c.Head != "worktree" || c.PatchRef == "" || c.RunID != f.run || c.ConversationID != "c" {
		t.Fatal(c)
	}
	event := must[*workspace.Event](t)(s.Follow(ctx, FollowRequest{After: after}))
	if event == nil || len(event.Put) != 1 || event.Put[0].(*workspace.Change).ID != c.ID {
		t.Fatal(event)
	}
	save("α🚀z")
	if head := must[string](t)(s.Head(ctx)); head != event.Cursor {
		t.Fatal("same capture published twice")
	}
	req := PatchRequest{ChangeID: c.ID, ChangeRev: c.Rev, ChunkBytes: 1}
	first := must[workspace.Page](t)(s.Patch(ctx, req))
	if first.Next == "" || first.Items[0].(*workspace.Chunk).Text != "α" {
		t.Fatal(first)
	}
	req.Page = first.Next
	s = reopen(t, s)
	second := must[workspace.Page](t)(s.Patch(ctx, req))
	if second.Items[0].(*workspace.Chunk).Text != "🚀" {
		t.Fatal(second)
	}
	save("later")
	if _, err := s.Patch(ctx, req); !errors.Is(err, ErrStaleRevision) {
		t.Fatal(err)
	}
	newer := snapshotChanges(t, s)[0]
	if newer.ID != c.ID || newer.Rev == c.Rev || newer.PatchRef == c.PatchRef {
		t.Fatal(newer)
	}
	req.ChangeRev = newer.Rev
	if _, err := s.Patch(ctx, req); !errors.Is(err, ErrPageExpired) {
		t.Fatal("mixed page token", err)
	}
	after = must[string](t)(s.Head(ctx))
	if err := s.RecordReading(ctx, Reading{ConversationID: "c", Conversation: &ConversationUpdate{Generation: "g2", Availability: "online"}}); err != nil {
		t.Fatal(err)
	}
	event = must[*workspace.Event](t)(s.Follow(ctx, FollowRequest{After: after}))
	if event == nil || len(event.Remove) != 1 || event.Remove[0].Kind != "change" || event.Remove[0].ID != c.ID {
		t.Fatal(event)
	}
	if err := s.RecordChanges(ctx, f, base, map[string]string{"file": "late"}); !errors.Is(err, ErrNotFound) {
		t.Fatal("late capture", err)
	}
	if len(snapshotChanges(t, s)) != 0 {
		t.Fatal("old changes survived generation")
	}
	req.Page = ""
	if _, err := s.Patch(ctx, req); !errors.Is(err, ErrNotFound) {
		t.Fatal("old bytes survived generation", err)
	}
}

func TestReplayingEarlierTurnsKeepsTheirSavedChanges(t *testing.T) {
	s, _ := openTest(t)
	first := changeSource(t, s, "file")
	base := strings.Repeat("a", 40)
	if err := s.RecordChanges(ctx, first, base, map[string]string{"file": "before"}); err != nil {
		t.Fatal(err)
	}
	original := snapshotChanges(t, s)[0]
	next := RunUpdate{Native: "next", Phase: "running", StartedAt: time.Now().Add(time.Minute)}
	feed := newFeed(s, "c")
	feed.name = "later"
	feed.read(t, 1, Reading{Runs: []RunUpdate{next}})
	// Git started before the next turn, but the folder has moved on.
	if err := s.RecordChanges(ctx, first, base, map[string]string{"file": "during"}); !errors.Is(err, ErrNotFound) {
		t.Fatal("published during another turn", err)
	}
	next.Phase, next.EndedAt = "completed", next.StartedAt.Add(time.Second)
	tool := &harness.ToolBody{State: harness.StateOK, Files: []harness.FileChange{{Path: "file"}}}
	feed.read(t, 1, Reading{
		Runs:     []RunUpdate{next},
		Messages: []SourceMessage{{Key: "later", Author: "agent", State: "complete", RunNative: next.Native, Item: &harness.Item{ID: "later", Kind: harness.KindTool, Tool: tool}}},
	})
	s = reopen(t, s)
	if _, err := s.ChangeFiles(ctx, first.source); !errors.Is(err, ErrNotFound) {
		t.Fatal("replay queued an old turn", err)
	}
	if err := s.RecordChanges(ctx, first, "", nil); !errors.Is(err, ErrNotFound) {
		t.Fatal("clean folder removed an old capture", err)
	}
	source := first.source
	source.Native = next.Native
	second := must[ChangeFiles](t)(s.ChangeFiles(ctx, source))
	if err := s.RecordChanges(ctx, second, base, map[string]string{"file": "after"}); err != nil {
		t.Fatal(err)
	}
	if got := snapshotChanges(t, s); len(got) != 2 {
		t.Fatalf("got %d changes for two turns", len(got))
	}
	page := must[workspace.Page](t)(s.Patch(ctx, PatchRequest{ChangeID: original.ID, ChangeRev: original.Rev}))
	if text := page.Items[0].(*workspace.Chunk).Text; text != "before" {
		t.Fatal(text)
	}
}

func TestOverBudgetChangesNeverYieldPartialPatches(t *testing.T) {
	s, _ := openTest(t)
	f := changeSource(t, s, "a", "b", "c", "d", "e", "f", "g", "h", "i", "j")
	full := strings.Repeat("x", MaxPatchBytes)
	patches := map[string]string{"a": full + "!"}
	for _, name := range f.paths[1:] {
		patches[name] = full
	}
	if err := s.RecordChanges(ctx, f, strings.Repeat("a", 40), patches); err != nil {
		t.Fatal(err)
	}
	got := snapshotChanges(t, s)
	if len(got) != MaxConversationPatchBytes/MaxPatchBytes {
		t.Fatalf("%d files kept", len(got))
	}
	for _, c := range got {
		if c.Path == "a" {
			t.Fatal("over limit patch kept")
		}
	}
	if err := s.RecordChanges(ctx, f, "", nil); err != nil {
		t.Fatal(err)
	}
	if len(snapshotChanges(t, s)) != 0 {
		t.Fatal("clean worktree still has a patch")
	}
}
