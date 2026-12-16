package store

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/wire/workspace"
)

// readAll reads every snapshot page and checks they share one cursor.
func readAll(t *testing.T, s *Store, req SnapshotRequest) (map[string]workspace.Item, string, int) {
	t.Helper()
	items := map[string]workspace.Item{}
	pages, cursor := 0, ""
	for {
		page := must[workspace.Page](t)(s.Snapshot(ctx, req))
		pages++
		if cursor == "" {
			cursor = page.Cursor
		} else if page.Cursor != cursor {
			t.Fatalf("page %d cursor %s, first page %s", pages, page.Cursor, cursor)
		}
		for _, item := range page.Items {
			id := identity(item)
			key := id.Kind + "/" + id.ID
			if _, dup := items[key]; dup {
				t.Fatalf("%s twice in one snapshot", key)
			}
			items[key] = item
		}
		if page.Next == "" {
			return items, cursor, pages
		}
		req.Page = page.Next
	}
}

func TestASnapshotSpansPagesThatShareACursor(t *testing.T) {
	s, _ := openTest(t)
	seedConversation(t, s, "c1")
	seedConversation(t, s, "c2")
	f := newFeed(s, "c1")
	q := openRequest(t, f, "q1")
	for i := range 30 {
		send(t, s, fmt.Sprintf("k%d", i), strings.Repeat("x", 1000))
	}
	items, cursor, pages := readAll(t, s, SnapshotRequest{MaxBytes: 8 << 10, Recent: 20})
	if pages < 3 {
		t.Fatalf("%d pages, want several", pages)
	}
	for _, key := range []string{"conversation/c1", "conversation/c2", "draft/c1", "request/" + q, "receipt/k29"} {
		if items[key] == nil {
			t.Errorf("snapshot lacks %s", key)
		}
	}
	messages := 0
	for k := range items {
		if strings.HasPrefix(k, "message/") {
			messages++
		}
	}
	if messages != 20 {
		t.Fatalf("%d messages, want the 20 most recent", messages)
	}
	send(t, s, "late", "after the snapshot")
	events := must[[]Event](t)(s.Follow(ctx, FollowRequest{After: cursor}))
	if len(events) != 1 || events[0].Previous != cursor {
		t.Fatalf("follow after the snapshot: %+v", events)
	}
}

func TestACursorFromAnotherEpochHasExpired(t *testing.T) {
	s, _ := openTest(t)
	if _, err := s.Follow(ctx, FollowRequest{After: "other.0"}); !errors.Is(err, ErrCursorExpired) {
		t.Fatalf("got %v", err)
	}
	if _, err := s.Snapshot(ctx, SnapshotRequest{Page: encodeToken(pageToken{Epoch: "other"})}); !errors.Is(err, ErrPageExpired) {
		t.Fatalf("page of another epoch: %v", err)
	}
}

func TestEventsAreKeptForALimitedCountAndAge(t *testing.T) {
	opts, clock := testOptions(t.TempDir())
	opts.MaxEvents = 5
	s := must[*Store](t)(Open(ctx, opts))
	defer s.Close()
	start := must[string](t)(s.Head(ctx))
	seedConversation(t, s, "c1")
	for i := range 4 {
		send(t, s, fmt.Sprintf("k%d", i), "x")
	}
	if _, err := s.Follow(ctx, FollowRequest{After: start}); err != nil {
		t.Fatalf("five batches kept: %v", err)
	}
	send(t, s, "k9", "x")
	if _, err := s.Follow(ctx, FollowRequest{After: start}); !errors.Is(err, ErrCursorExpired) {
		t.Fatalf("past the count: %v", err)
	}
	recent := must[string](t)(s.Head(ctx))
	send(t, s, "k10", "x")
	clock.Advance(8 * 24 * time.Hour)
	send(t, s, "k11", "x")
	if _, err := s.Follow(ctx, FollowRequest{After: recent}); !errors.Is(err, ErrCursorExpired) {
		t.Fatalf("past the age: %v", err)
	}
}

func TestALongBodyIsReadInPagesAtOneRevision(t *testing.T) {
	s, _ := openTest(t)
	seedConversation(t, s, "c1")
	body := strings.Repeat("Δ retry 100%\n", 3000)
	r := send(t, s, "k1", body)
	page := must[workspace.Page](t)(s.History(ctx, HistoryRequest{ConversationID: "c1", Direction: "before"}))
	m := page.Items[0].(*workspace.Message)
	if m.Body != nil || m.BodyRef == "" {
		t.Fatalf("a %d byte body was inlined", len(body))
	}
	var got strings.Builder
	req := BodyRequest{MessageID: r.MessageID, MessageRev: m.Rev, ChunkBytes: 1001}
	for {
		p := must[workspace.Page](t)(s.Body(ctx, req))
		got.WriteString(p.Items[0].(*workspace.Chunk).Text)
		if p.Next == "" {
			break
		}
		req.Page = p.Next
	}
	if got.String() != body {
		t.Fatal("joined chunks differ from the body")
	}
	req.MessageRev = "99"
	if _, err := s.Body(ctx, req); !errors.Is(err, ErrStaleRevision) {
		t.Fatalf("stale revision: %v", err)
	}
}

func TestHistoryPagesBothWays(t *testing.T) {
	s, _ := openTest(t)
	seedConversation(t, s, "c1")
	var ids []string
	for i := range 10 {
		ids = append(ids, send(t, s, fmt.Sprintf("k%d", i), "x").MessageID)
	}
	before := must[workspace.Page](t)(s.History(ctx, HistoryRequest{ConversationID: "c1", Direction: "before", MessageID: ids[5], Limit: 3}))
	after := must[workspace.Page](t)(s.History(ctx, HistoryRequest{ConversationID: "c1", Direction: "after", MessageID: ids[5], Limit: 3}))
	got := func(p workspace.Page) (out []string) {
		for _, it := range p.Items {
			out = append(out, identity(it).ID)
		}
		return out
	}
	if b, a := got(before), got(after); fmt.Sprint(b) != fmt.Sprint(ids[2:5]) || fmt.Sprint(a) != fmt.Sprint(ids[6:9]) {
		t.Fatalf("before %v after %v", b, a)
	}
}

func TestPositionsBeyondTheExactRangeOfADoubleStayExact(t *testing.T) {
	s, _ := openTest(t)
	seedConversation(t, s, "c1")
	if _, err := s.db.Exec(`UPDATE conversation SET next_position = 9007199254740993 WHERE id = 'c1'`); err != nil {
		t.Fatal(err)
	}
	r := send(t, s, "k1", "x")
	page := must[workspace.Page](t)(s.History(ctx, HistoryRequest{ConversationID: "c1", Direction: "after"}))
	m := page.Items[0].(*workspace.Message)
	if m.ID != r.MessageID || m.Position != "9007199254740993" {
		t.Fatalf("position %s", m.Position)
	}
}
