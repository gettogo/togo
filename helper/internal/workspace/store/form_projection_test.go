package store

import (
	"encoding/json"
	"errors"
	"slices"
	"testing"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/wire/workspace"
)

func projectionFeed(t *testing.T, s *Store) (*feed, RequestUpdate) {
	t.Helper()
	seedConversation(t, s, "c1")
	f := newFeed(s, "c1")
	q := RequestUpdate{RunNative: "u1", Native: "q1", Question: "Where?", ResponseMode: "live", State: "open",
		Action:  workspace.Action{Kind: "question", Target: "shop"},
		Choices: []workspace.Choice{{ID: "local", Label: "Local"}},
		Form: &workspace.Form{Questions: []harness.Question{
			{ID: "where", Prompt: "Where?", Options: []harness.Choice{{ID: "local", Label: "Local"}}},
			{ID: "name", Prompt: "What should it be called?", AllowText: true},
		}}}
	f.read(t, 1, Reading{Conversation: &ConversationUpdate{SessionID: "session"},
		Runs: []RunUpdate{{Native: "u1", Phase: "waiting", StartedAt: time1}}, Requests: []RequestUpdate{q}})
	return f, q
}

func TestFormSnapshotsAndReplayProjectTheSameRequest(t *testing.T) {
	s, _ := openTest(t)
	before := must[string](t)(s.Head(ctx))
	projectionFeed(t, s)
	open := must[[]OpenRequest](t)(s.OpenRequests(ctx, "session"))
	if len(open) != 1 || open[0].Form == nil || len(open[0].Form.Questions) != 2 ||
		len(open[0].Choices) != 1 || open[0].ResponseMode != "live" {
		t.Fatal("the source reader needs the full request and the legacy choices")
	}
	head := must[string](t)(s.Head(ctx))
	for _, forms := range []bool{false, true} {
		items, cursor, _ := readAll(t, s, SnapshotRequest{Forms: forms, MaxBytes: 1})
		ev := must[*Event](t)(s.Follow(ctx, FollowRequest{After: before, Forms: forms}))
		if ev == nil || cursor != head || ev.Cursor != head {
			t.Fatalf("forms=%t: the two projections must share a cursor", forms)
		}
		c := items["conversation/c1"].(*workspace.Conversation)
		q := items["request/"+open[0].ID].(*workspace.Request)
		if slices.Contains(c.Actions, "answer") != forms || q.Rev != rev(open[0].Rev) {
			t.Fatalf("forms=%t: actions %v, request revision %s", forms, c.Actions, q.Rev)
		}
		if forms {
			if q.Form == nil || len(q.Form.Questions) != 2 || q.Form.Questions[1].ID != "name" ||
				q.ResponseMode != "live" || q.Choices != nil {
				t.Fatal("negotiated view lost the complete live form")
			}
		} else if q.Form != nil || q.ResponseMode != "terminal" || len(q.Choices) != 1 || q.Choices[0].ID != "local" {
			t.Fatal("older view must show the first field for display only")
		}
		seen := 0
		for _, item := range ev.Put {
			id := identity(item)
			if id.Kind == kindConversation || id.Kind == kindRequest {
				got := must[[]byte](t)(json.Marshal(item))
				want := must[[]byte](t)(json.Marshal(items[id.Kind+"/"+id.ID]))
				if !slices.Equal(got, want) {
					t.Fatalf("forms=%t: replay differs from snapshot for %s", forms, id.Kind)
				}
				seen++
			}
		}
		if seen != 2 {
			t.Fatalf("forms=%t: missing conversation or request from replay", forms)
		}
	}
}

func TestFormPagesAndBatchLimitsUseTheNegotiatedView(t *testing.T) {
	s, _ := openTest(t)
	before := must[string](t)(s.Head(ctx))
	projectionFeed(t, s)
	legacy := must[workspace.Page](t)(s.Snapshot(ctx, SnapshotRequest{}))
	limit := 0
	for _, item := range legacy.Items {
		limit += len(must[[]byte](t)(json.Marshal(item))) + 1
	}
	for _, forms := range []bool{false, true} {
		page := must[workspace.Page](t)(s.Snapshot(ctx, SnapshotRequest{Forms: forms, MaxBytes: limit}))
		if (page.Next != "") != forms {
			t.Fatalf("forms=%t: only the legacy snapshot fits on one page", forms)
		}
		_, err := s.Follow(ctx, FollowRequest{After: before, Forms: forms, MaxBytes: limit})
		if forms && !errors.Is(err, ErrBatchTooLarge) || !forms && err != nil {
			t.Fatalf("forms=%t: only the legacy batch should fit, got %v", forms, err)
		}
		first := must[workspace.Page](t)(s.Snapshot(ctx, SnapshotRequest{Forms: forms, MaxBytes: 1}))
		_, err = s.Snapshot(ctx, SnapshotRequest{Page: first.Next, Forms: !forms})
		if !errors.Is(err, ErrPageExpired) {
			t.Fatalf("forms=%t: a page token changed projection: %v", forms, err)
		}
	}
}

func TestTerminalFormDoesNotSuppressAnotherLiveAnswer(t *testing.T) {
	s, _ := openTest(t)
	f, q := projectionFeed(t, s)
	q.ResponseMode = "terminal"
	f.read(t, 1, Reading{Requests: []RequestUpdate{q}})
	for _, forms := range []bool{false, true} {
		items, _, _ := readAll(t, s, SnapshotRequest{Forms: forms})
		if slices.Contains(items["conversation/c1"].(*workspace.Conversation).Actions, "answer") {
			t.Fatalf("forms=%t: a terminal-only form offered answer", forms)
		}
		for _, item := range items {
			if r, ok := item.(*workspace.Request); ok && (r.ResponseMode != "terminal" || (r.Form != nil) != forms) {
				t.Fatalf("forms=%t: terminal-only request changed mode or shape", forms)
			}
		}
	}
	id := openRequest(t, f, "ordinary")
	for _, forms := range []bool{false, true} {
		items, _, _ := readAll(t, s, SnapshotRequest{Forms: forms})
		r := items["request/"+id].(*workspace.Request)
		if r.Form != nil || len(r.Choices) != 2 || r.ResponseMode != "live" ||
			!slices.Contains(items["conversation/c1"].(*workspace.Conversation).Actions, "answer") {
			t.Fatalf("forms=%t: separate live scalar request must still offer answer", forms)
		}
	}
}
