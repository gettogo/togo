package rpc

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	jsonrpc "github.com/gettogo/togo/helper/internal/rpc"
	"github.com/gettogo/togo/helper/internal/wire/workspace"
	"github.com/gettogo/togo/helper/internal/workspace/store"
)

func queue(id, conv, gen, body string) workspace.Command {
	return workspace.Command{CommandID: id, Op: "send", ConversationID: conv, Generation: gen, Mode: "queue",
		Content: &workspace.Content{Text: body}}
}

func (c *client) cursor() string {
	c.t.Helper()
	var page workspace.Page
	c.call("workspace.read", workspace.Read{View: "snapshot"}).ok(c.t, &page)
	for page.Next != "" {
		next := page.Next
		cursor := page.Cursor
		c.call("workspace.read", workspace.Read{View: "snapshot", Page: next}).ok(c.t, &page)
		page.Cursor = cursor
	}
	return page.Cursor
}

func TestFollowConfirmsReplaysThenGoesLiveWithoutAGap(t *testing.T) {
	f := newFixture(t)
	gen := f.conversation("c1")
	c := f.open(1 << 20)
	from := c.cursor()
	c.call("workspace.command", queue("k1", "c1", gen, "one")).ok(t, nil)
	c.call("workspace.command", queue("k2", "c1", gen, "two")).ok(t, nil)
	id := c.send("workspace.follow", workspace.Follow{After: from})
	var res workspace.Follow
	c.await(id).ok(t, &res)
	if res.After != from {
		t.Fatalf("follow = %+v", res)
	}
	cursor := c.eventUntil(from, "receipt", "k2")
	c.mu.Lock()
	order := slices.Clone(c.order)
	c.mu.Unlock()
	if i := slices.Index(order, id); i < 0 || slices.Contains(order[:i], "") {
		t.Errorf("an event came before the follow reply: %q", order)
	}
	other := f.open(1 << 20)
	other.call("workspace.command", queue("k3", "c1", gen, "three")).ok(t, nil)
	c.eventUntil(cursor, "receipt", "k3")
}

func TestASecondFollowReplacesTheFirst(t *testing.T) {
	f := newFixture(t)
	gen := f.conversation("c1")
	c := f.open(1 << 20)
	from := c.cursor()
	c.call("workspace.follow", workspace.Follow{After: from}).ok(t, nil)
	c.call("workspace.command", queue("k1", "c1", gen, "one")).ok(t, nil)
	cursor := c.eventUntil(from, "receipt", "k1")
	c.call("workspace.follow", workspace.Follow{After: cursor}).ok(t, nil)
	c.call("workspace.command", queue("k2", "c1", gen, "two")).ok(t, nil)
	c.eventUntil(cursor, "receipt", "k2")
	if r := c.call("workspace.follow", workspace.Follow{After: "old"}); r.conflict() != "cursor_expired" {
		t.Errorf("stale cursor = %s", r.raw)
	}
}

// A client that stops reading costs no one else anything. Its writes are
// left to wait a minute here, so any command held up by it would show.
func TestAClientThatStopsReadingSlowsNoOne(t *testing.T) {
	defer func(d time.Duration) { writeStall = d }(writeStall)
	writeStall = time.Minute
	f := newFixture(t)
	gen := f.conversation("c1")
	silent := f.open(1 << 20)
	silent.call("workspace.follow", workspace.Follow{After: silent.cursor()}).ok(t, nil)
	silent.stopReading()
	c := f.open(1 << 20)
	for i := range 100 {
		start := time.Now()
		c.call("workspace.command", queue("k"+strings.Repeat("x", i), "c1", gen, "text")).ok(t, nil)
		if d := time.Since(start); d > 5*time.Second {
			t.Fatalf("command %d took %v beside a silent client", i, d)
		}
	}
	silent.conn.Close()
}

// A client that stops reading loses only its own stream, and resumes from
// the last event it received.
func TestAClientThatStopsReadingLosesOnlyItsStream(t *testing.T) {
	defer func(d time.Duration) { writeStall = d }(writeStall)
	writeStall = 300 * time.Millisecond
	f := newFixture(t)
	gen := f.conversation("c1")
	silent := f.open(1 << 20)
	from := silent.cursor()
	silent.call("workspace.follow", workspace.Follow{After: from}).ok(t, nil)
	silent.stopReading()
	c := f.open(1 << 20)
	for i := range 20 {
		c.call("workspace.command", queue("k"+strings.Repeat("x", i), "c1", gen, "text")).ok(t, nil)
	}
	select {
	case err := <-silent.served:
		if err == nil {
			t.Error("the silent stream ended without an error")
		}
	case <-time.After(patience):
		t.Fatal("the silent stream was kept open")
	}
	back := f.open(1 << 20)
	back.call("workspace.follow", workspace.Follow{After: from}).ok(t, nil)
	back.eventUntil(from, "receipt", "k"+strings.Repeat("x", 19))
}

// bigReading commits one batch with n messages of size bytes each.
func bigReading(t *testing.T, f *fixture, conv string, from int64, n, size int) {
	t.Helper()
	var msgs []store.SourceMessage
	for i := range n {
		msgs = append(msgs, store.SourceMessage{Key: conv + "-m" + string(rune('A'+i%26)) + strings.Repeat("z", i/26), Author: "agent",
			State: "complete", Body: strings.Repeat("a", size), At: time.Now()})
	}
	err := f.db.RecordReading(context.Background(), store.Reading{ConversationID: conv, Feed: "transcript", Identity: "f-" + conv,
		From: from, To: from + 1, Messages: msgs})
	if err != nil {
		t.Fatal(err)
	}
}

func (c *client) maxSize() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Max(c.sizes)
}

// A batch too large for the frame becomes a reset. A client that follows
// the reset rule (new snapshot, follow from its cursor) gets through.
func TestAnOversizedBatchBecomesAResetAndASnapshotGetsThrough(t *testing.T) {
	f := newFixture(t)
	gen := f.conversation("c1")
	c := f.open(minFrame)
	from := c.cursor()
	c.call("workspace.follow", workspace.Follow{After: from}).ok(t, nil)
	bigReading(t, f, "c1", 0, 70, 15<<10)
	var reset workspace.Reset
	if err := json.Unmarshal(c.event(), &reset); err != nil || reset.Reset != "frame_limit" {
		t.Fatalf("reset = %+v", reset)
	}
	items, cursor := c.snapshot()
	messages := 0
	for _, item := range items {
		if _, ok := item.(*workspace.Message); ok {
			messages++
		}
	}
	// A snapshot carries the newest fifty of a conversation.
	if messages != 50 {
		t.Errorf("snapshot has %d messages, want 50", messages)
	}
	c.call("workspace.follow", workspace.Follow{After: cursor}).ok(t, nil)
	c.call("workspace.command", queue("k1", "c1", gen, "after")).ok(t, nil)
	c.eventUntil(cursor, "receipt", "k1")
	if got := c.maxSize(); got > minFrame {
		t.Errorf("a frame of %d bytes went over %d", got, minFrame)
	}
}

func TestLongPagesAndBodiesFitTheFrame(t *testing.T) {
	f := newFixture(t)
	f.conversation("c1")
	bigReading(t, f, "c1", 0, 40, 15<<10)
	long := strings.Repeat("<a & \"b\">\n", 6<<10)
	err := f.db.RecordReading(context.Background(), store.Reading{ConversationID: "c1", Feed: "transcript", Identity: "f-c1",
		From: 1, To: 2, Messages: []store.SourceMessage{{Key: "long", Author: "agent", State: "complete", Body: long, At: time.Now()}}})
	if err != nil {
		t.Fatal(err)
	}
	c := f.open(minFrame)
	items, _ := c.snapshot()
	seen := map[string]bool{}
	var ref *workspace.Message
	for _, item := range items {
		if m, ok := item.(*workspace.Message); ok {
			if seen[m.ID] {
				t.Errorf("message %s twice", m.ID)
			}
			seen[m.ID] = true
			if m.BodyRef != "" {
				ref = m
			}
		}
	}
	if len(seen) != 41 || ref == nil {
		t.Fatalf("snapshot has %d messages, reference %v", len(seen), ref != nil)
	}
	var joined strings.Builder
	read := workspace.Read{View: "body", MessageID: ref.ID, MessageRev: ref.Rev}
	pages := 0
	for {
		var page workspace.Page
		c.call("workspace.read", read).ok(t, &page)
		pages++
		joined.WriteString(page.Items[0].(*workspace.Chunk).Text)
		if page.Next == "" {
			break
		}
		read.Page = page.Next
	}
	if joined.String() != long || pages < 1 {
		t.Errorf("body read in %d pages, equal %v", pages, joined.String() == long)
	}
	if got := c.maxSize(); got > minFrame {
		t.Errorf("a frame of %d bytes went over %d", got, minFrame)
	}
}

func TestHistoryPagesToTheOldestMessage(t *testing.T) {
	f := newFixture(t)
	f.conversation("c1")
	bigReading(t, f, "c1", 0, 120, 10)
	c := f.open(1 << 20)
	read := workspace.Read{View: "messages", ConversationID: "c1", Direction: "before"}
	var ids []string
	for range 10 {
		var page workspace.Page
		c.call("workspace.read", read).ok(t, &page)
		var batch []string
		for _, item := range page.Items {
			batch = append(batch, item.(*workspace.Message).ID)
		}
		ids = append(batch, ids...)
		if page.Next == "" {
			break
		}
		read.Page = page.Next
	}
	if len(ids) != 120 || len(slices.Compact(slices.Clone(ids))) != 120 {
		t.Fatalf("history read %d messages", len(ids))
	}
	if r := c.call("workspace.read", workspace.Read{View: "messages", ConversationID: "c1", Direction: "before", Page: "bad"}); r.conflict() != "page_expired" {
		t.Errorf("bad page = %s", r.raw)
	}
	var one workspace.Page
	c.call("workspace.read", workspace.Read{View: "message", ConversationID: "c1", MessageID: ids[0]}).ok(t, &one)
	if len(one.Items) != 1 || one.Items[0].(*workspace.Message).ID != ids[0] {
		t.Errorf("point read of the oldest = %+v", one)
	}
	c.call("workspace.read", workspace.Read{View: "message", ConversationID: "c1", MessageID: ids[57]}).ok(t, &one)
	if len(one.Items) != 1 || one.Items[0].(*workspace.Message).ID != ids[57] {
		t.Errorf("point read = %+v", one)
	}
	if r := c.call("workspace.read", workspace.Read{View: "message", ConversationID: "c2", MessageID: ids[3]}); r.Error == nil || r.Error.Code != jsonrpc.CodeNotFound {
		t.Errorf("message from another conversation = %s", r.raw)
	}
}

// Shutdown lets a command that has begun commit and answer, refuses new
// ones, and delivers every commit to each follower before it returns.
func TestShutdownFinishesCommitsAndDrainsFollowers(t *testing.T) {
	f := newFixture(t)
	gen := f.conversation("c1")
	follower := f.open(1 << 20)
	from := follower.cursor()
	follower.call("workspace.follow", workspace.Follow{After: from}).ok(t, nil)
	c := f.open(1 << 20)
	hold, entered := make(chan struct{}), make(chan struct{})
	commandHook = func() { close(entered); <-hold }
	t.Cleanup(func() { commandHook = nil })
	id := c.send("workspace.command", queue("k1", "c1", gen, "in flight"))
	<-entered
	commandHook = nil
	stopped := make(chan struct{})
	go func() { f.srv.Shutdown(context.Background()); close(stopped) }()
	select {
	case <-stopped:
		t.Fatal("shutdown returned while a command was committing")
	case <-time.After(100 * time.Millisecond):
	}
	if r := c.call("workspace.command", queue("k2", "c1", gen, "late")); r.Error == nil || r.Error.Code != jsonrpc.CodeInternal {
		t.Errorf("command after shutdown began = %s", r.raw)
	}
	close(hold)
	var r workspace.Receipt
	c.await(id).ok(t, &r)
	if r.State != "accepted" {
		t.Errorf("in-flight command = %+v", r)
	}
	<-stopped
	head, err := f.db.Head(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if got := follower.eventUntil(from, "receipt", "k1"); got != head {
		t.Errorf("follower stopped at %s, head is %s", got, head)
	}
	if f.srv.Available() {
		t.Error("still offered after shutdown")
	}
}

// A truncated or oversized frame ends its own stream; the others go on.
func TestABadFrameEndsOnlyItsStream(t *testing.T) {
	f := newFixture(t)
	gen := f.conversation("c1")
	good := f.open(1 << 20)
	from := good.cursor()
	good.call("workspace.follow", workspace.Follow{After: from}).ok(t, nil)
	oversized, truncated := f.open(1<<20), f.open(1<<20)
	oversized.call("workspace.follow", workspace.Follow{After: from}).ok(t, nil)
	oversized.conn.Write([]byte{0x00, 0x10, 0x00, 0x01})
	truncated.conn.Write([]byte{0x00, 0x00, 0x01, 0x00, '{'})
	truncated.conn.Close()
	for name, c := range map[string]*client{"oversized": oversized, "truncated": truncated} {
		select {
		case err := <-c.served:
			if err == nil || name == "oversized" && !errors.Is(err, jsonrpc.ErrFrameTooLarge) {
				t.Errorf("%s stream ended with %v", name, err)
			}
		case <-time.After(patience):
			t.Fatalf("%s stream still served", name)
		}
	}
	good.call("workspace.command", queue("k1", "c1", gen, "after")).ok(t, nil)
	good.eventUntil(from, "receipt", "k1")
}

// The store bounds a body below the smallest frame, so splitting is
// exercised here against a smaller limit than any stream can set.
func TestABodyIsSplitToFitAndJoinsWhole(t *testing.T) {
	f := newFixture(t)
	f.conversation("c1")
	long := strings.Repeat("<a & \"b\">\n\u00e9", 5<<10)
	err := f.db.RecordReading(context.Background(), store.Reading{ConversationID: "c1", Feed: "transcript", Identity: "f-c1",
		From: 0, To: 1, Messages: []store.SourceMessage{{Key: "long", Author: "agent", State: "complete", Body: long, At: time.Now()}}})
	if err != nil {
		t.Fatal(err)
	}
	page, err := f.db.History(context.Background(), store.HistoryRequest{ConversationID: "c1", Direction: "before", Limit: 1})
	if err != nil {
		t.Fatal(err)
	}
	m := page.Items[0].(*workspace.Message)
	const limit = 8 << 10
	read := workspace.Read{View: "body", MessageID: m.ID, MessageRev: m.Rev}
	var joined strings.Builder
	for pages := 0; ; pages++ {
		b, err := body(context.Background(), f.db, read, limit)
		if err != nil {
			t.Fatal(err)
		}
		if len(b) > limit {
			t.Fatalf("page of %d bytes over %d", len(b), limit)
		}
		var got workspace.Page
		if err := json.Unmarshal(b, &got); err != nil {
			t.Fatal(err)
		}
		joined.WriteString(got.Items[0].(*workspace.Chunk).Text)
		if got.Next == "" {
			if joined.String() != long || pages < 5 {
				t.Errorf("joined %d pages, equal %v", pages+1, joined.String() == long)
			}
			return
		}
		read.Page = got.Next
	}
}

// A follow from before an oversized span is confirmed, then reset at once,
// and the confirmation names only the cursor asked from.
func TestAFollowIntoAnOversizedSpanIsConfirmedThenReset(t *testing.T) {
	f := newFixture(t)
	f.conversation("c1")
	c := f.open(minFrame)
	from := c.cursor()
	bigReading(t, f, "c1", 0, 70, 15<<10)
	var res workspace.Follow
	c.call("workspace.follow", workspace.Follow{After: from}).ok(t, &res)
	var reset workspace.Reset
	if err := json.Unmarshal(c.event(), &reset); err != nil || reset.Reset != "frame_limit" || res.After != from {
		t.Fatalf("follow = %+v, then %+v", res, reset)
	}
	// Following the same cursor again leads back into the same span.
	c.call("workspace.follow", workspace.Follow{After: from}).ok(t, nil)
	if err := json.Unmarshal(c.event(), &reset); err != nil || reset.Reset != "frame_limit" {
		t.Fatalf("second follow then %+v", reset)
	}
}
