package rpc

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	jsonrpc "github.com/gettogo/togo/helper/internal/rpc"
	"github.com/gettogo/togo/helper/internal/wire/workspace"
	"github.com/gettogo/togo/helper/internal/workspace/store"
)

// prompt is a user item with the most text the engine allows, all of it
// escaped on the wire, and images pictures at the full inline size.
func prompt(images int) *harness.Item {
	item := &harness.Item{ID: "i1", Seq: 1, At: time.Now(), Kind: "user",
		User: &harness.UserBody{Text: strings.Repeat("<", harness.MaxItemText), Source: "phone"}}
	for range images {
		item.User.Images = append(item.User.Images, harness.ImageRef{Path: "/" + strings.Repeat("<", 1023), MediaType: "image/png",
			Bytes: harness.MaxInlineImage, Data: strings.Repeat("A", (harness.MaxInlineImage*4+2)/3)})
	}
	return item
}

func recordItem(t *testing.T, f *fixture, conv, key string, item *harness.Item) {
	t.Helper()
	err := f.db.RecordReading(context.Background(), store.Reading{ConversationID: conv, Feed: "transcript", Identity: "f-" + conv + key,
		From: 0, To: 1, Messages: []store.SourceMessage{{Key: key, Author: "user", State: "complete", Item: item, At: time.Now()}}})
	if err != nil {
		t.Fatal(err)
	}
}

// The smallest frame a stream may open with carries the largest record
// the engine's limits allow, in a snapshot and in history.
func TestTheSmallestFrameCarriesTheLargestLegalRecord(t *testing.T) {
	f := newFixture(t)
	f.conversation("c1")
	recordItem(t, f, "c1", "big", prompt(harness.MaxImagesPerItem))
	c := f.dial(true)
	c.hello(true)
	if r := c.call("workspace.open", workspace.Open{Features: []string{}, MaxFrame: minFrame - 1}); r.Error == nil || r.Error.Code != jsonrpc.CodeInvalidParams {
		t.Fatalf("open below the floor = %s", r.raw)
	}
	c = f.open(minFrame)
	items, _ := c.snapshot()
	var found bool
	for _, item := range items {
		if m, ok := item.(*workspace.Message); ok && m.Item != nil {
			found = len(m.Item.User.Images) == harness.MaxImagesPerItem && m.Item.User.Images[7].Data != ""
		}
	}
	if !found {
		t.Error("the largest record did not arrive whole")
	}
	var page workspace.Page
	c.call("workspace.read", workspace.Read{View: "messages", ConversationID: "c1", Direction: "before"}).ok(t, &page)
	if got := c.maxSize(); got > minFrame {
		t.Errorf("frame of %d bytes over %d", got, minFrame)
	}
}

// A record past the engine's limits still arrives, without its inline
// picture data, and the page and the stream go on.
func TestARecordTooLargeArrivesWithoutItsPictures(t *testing.T) {
	f := newFixture(t)
	var mu sync.Mutex
	var logged []string
	f.srv.logf = func(format string, args ...any) {
		mu.Lock()
		logged = append(logged, fmt.Sprintf(format, args...))
		mu.Unlock()
	}
	f.conversation("c1")
	recordItem(t, f, "c1", "huge", prompt(2*harness.MaxImagesPerItem))
	c := f.open(minFrame)
	check := func(items workspace.Items) {
		t.Helper()
		for _, item := range items {
			m, ok := item.(*workspace.Message)
			if !ok || m.Item == nil {
				continue
			}
			for _, img := range m.Item.User.Images {
				if img.Data != "" || img.MediaType != "image/png" || img.Bytes != harness.MaxInlineImage || img.Path == "" {
					t.Fatalf("image = %+v", img)
				}
			}
			if m.Item.User.Text != strings.Repeat("<", harness.MaxItemText) {
				t.Fatal("text changed")
			}
			return
		}
		t.Fatal("the message is missing")
	}
	items, _ := c.snapshot()
	check(items)
	var page workspace.Page
	c.call("workspace.read", workspace.Read{View: "messages", ConversationID: "c1", Direction: "before"}).ok(t, &page)
	check(page.Items)
	c.call("workspace.read", workspace.Read{View: "message", ConversationID: "c1", MessageID: page.Items[0].(*workspace.Message).ID}).ok(t, &page)
	check(page.Items)
	mu.Lock()
	defer mu.Unlock()
	if len(logged) == 0 {
		t.Error("nothing logged")
	}
	for _, l := range logged {
		if strings.Contains(l, "<<<") || strings.Contains(l, "AAAA") {
			t.Errorf("log holds content: %.80s", l)
		}
	}
}

// Reads past eight wait their turn in order, up to the stream's bound;
// past it they are answered busy, and a queued read whose client left is
// never run.
func TestReadsQueueInOrderAndPastTheBoundAreBusy(t *testing.T) {
	f := newFixture(t)
	c := f.open(1 << 20)
	release := make(chan struct{})
	entered := make(chan string, 100)
	readHook = func(p workspace.Read) { entered <- p.CommandID; <-release }
	t.Cleanup(func() { readHook = nil })
	ids := map[string]string{}
	for i := range maxQueuedReads {
		ids[fmt.Sprint(i)] = c.send("workspace.read", workspace.Read{View: "receipt", CommandID: fmt.Sprint(i)})
	}
	// The first eight run at once, in any order; the rest wait in order.
	first := map[string]bool{}
	for range maxReads {
		first[<-entered] = true
	}
	for i := range maxReads {
		if !first[fmt.Sprint(i)] {
			t.Fatalf("read %d did not run first: %v", i, first)
		}
	}
	select {
	case got := <-entered:
		t.Fatalf("a ninth read %s ran", got)
	case <-time.After(100 * time.Millisecond):
	}
	if r := c.call("workspace.read", workspace.Read{View: "receipt", CommandID: "over"}); r.conflict() != "busy" {
		t.Errorf("read past the bound = %s", r.raw)
	}
	// A command still goes through beside a full queue.
	if r := c.call("workspace.command", workspace.Command{CommandID: "k", Op: "draft.put", ConversationID: "none", Generation: "g", DraftRev: "1", Text: text("")}); r.Error != nil && r.Error.Code == jsonrpc.CodeInternal {
		t.Errorf("command beside a full queue = %s", r.raw)
	}
	for i := maxReads; i < maxQueuedReads; i++ {
		release <- struct{}{}
		if got := <-entered; got != fmt.Sprint(i) {
			t.Fatalf("read %s ran in place of %d", got, i)
		}
	}
	close(release)
	for i := range maxQueuedReads {
		if r := c.await(ids[fmt.Sprint(i)]); r.Error == nil || r.Error.Code != jsonrpc.CodeNotFound {
			t.Errorf("read %d = %s", i, r.raw)
		}
	}
}

func TestAQueuedReadOfAClientThatLeftNeverRuns(t *testing.T) {
	f := newFixture(t)
	c := f.open(1 << 20)
	release := make(chan struct{})
	entered := make(chan string, 100)
	readHook = func(p workspace.Read) { entered <- p.CommandID; <-release }
	t.Cleanup(func() { readHook = nil })
	for i := range maxReads + 4 {
		c.send("workspace.read", workspace.Read{View: "receipt", CommandID: fmt.Sprint(i)})
	}
	for range maxReads {
		<-entered
	}
	time.Sleep(50 * time.Millisecond)
	c.conn.Close()
	time.Sleep(100 * time.Millisecond)
	close(release)
	select {
	case got := <-entered:
		t.Errorf("read %s of a client that left ran", got)
	case <-time.After(300 * time.Millisecond):
	}
	_ = json.Marshal
}
