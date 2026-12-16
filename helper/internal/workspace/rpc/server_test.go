package rpc

import (
	"context"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	jsonrpc "github.com/gettogo/togo/helper/internal/rpc"
	"github.com/gettogo/togo/helper/internal/wire/workspace"
	"github.com/gettogo/togo/helper/internal/workspace/store"
)

func TestHelloOffersTheWorkspaceOnlyWhenAskedAndTheStoreIsOpen(t *testing.T) {
	f := newFixture(t)
	if got := f.dial(true).hello(false); !slices.Equal(got, baseCaps) {
		t.Errorf("no offer: %q", got)
	}
	if got := f.dial(true).hello(true); !slices.Equal(got, append(slices.Clone(baseCaps), "workspace.v1")) {
		t.Errorf("offer: %q", got)
	}
	f.srv.Shutdown(context.Background())
	if got := f.dial(true).hello(true); !slices.Equal(got, baseCaps) {
		t.Errorf("offer while stopping: %q", got)
	}
	none := New(Options{})
	f.srv = none
	if got := f.dial(true).hello(true); !slices.Equal(got, baseCaps) {
		t.Errorf("offer without a store: %q", got)
	}
}

// A version 1 client on the same daemon as a workspace client sees no
// workspace method and none of the new conflict reasons.
func TestAVersion1ClientBesideAWorkspaceClientSeesNothingNew(t *testing.T) {
	f := newFixture(t)
	ws := f.open(1 << 20)
	legacy := f.dial(true)
	legacy.hello(false)
	for _, m := range Methods {
		r := legacy.call(m, map[string]any{"after": "x", "view": "snapshot", "features": []string{}, "maxFrame": 1 << 20})
		if r.Error == nil || r.Error.Code != jsonrpc.CodeMethodNotFound || r.Error.Data != nil {
			t.Errorf("%s on a version 1 stream = %s", m, r.raw)
		}
	}
	if r := ws.call("workspace.follow", workspace.Follow{After: "old"}); r.conflict() != "cursor_expired" {
		t.Errorf("workspace stream follow = %s", r.raw)
	}
}

func TestOpenComesFirstAndOnce(t *testing.T) {
	f := newFixture(t)
	c := f.dial(true)
	c.hello(true)
	if r := c.call("workspace.read", workspace.Read{View: "snapshot"}); r.Error == nil || r.Error.Code != jsonrpc.CodeNotReady {
		t.Errorf("read before open = %s", r.raw)
	}
	var opened workspace.Opened
	c.call("workspace.open", workspace.Open{Features: []string{"assignments.v1"}, MaxFrame: 1 << 20}).ok(t, &opened)
	if opened.HostID != "h1" || opened.Epoch != f.db.Epoch() || len(opened.Features) != 0 || opened.MaxFrame != 1<<20 || opened.Routes == nil {
		t.Errorf("opened = %+v", opened)
	}
	if r := c.call("workspace.open", workspace.Open{Features: []string{}, MaxFrame: 1 << 20}); r.Error == nil || r.Error.Code != jsonrpc.CodeInvalidRequest {
		t.Errorf("second open = %s", r.raw)
	}
}

func TestOpenSettlesTheSmallerFrame(t *testing.T) {
	f := newFixture(t)
	c := f.dial(true)
	c.hello(true)
	var opened workspace.Opened
	c.call("workspace.open", workspace.Open{Features: []string{}, MaxFrame: minFrame + 1000}).ok(t, &opened)
	if opened.MaxFrame != minFrame+1000 {
		t.Errorf("maxFrame = %d", opened.MaxFrame)
	}
	for _, n := range []int{0, minFrame - 1, jsonrpc.MaxFrame + 1} {
		c := f.dial(true)
		c.hello(true)
		if r := c.call("workspace.open", workspace.Open{Features: []string{}, MaxFrame: n}); r.Error == nil || r.Error.Code != jsonrpc.CodeInvalidParams {
			t.Errorf("maxFrame %d = %s", n, r.raw)
		}
	}
}

func TestUnknownFieldsAreRefusedWithoutTheirValues(t *testing.T) {
	f := newFixture(t)
	c := f.open(1 << 20)
	r := c.call("workspace.command", map[string]any{"commandId": "k1", "op": "send", "secret": "Run the timeout test."})
	if r.Error == nil || r.Error.Code != jsonrpc.CodeInvalidParams {
		t.Fatalf("reply = %s", r.raw)
	}
	if strings.Contains(string(r.raw), "timeout") {
		t.Errorf("reply repeats the command: %s", r.raw)
	}
	r = c.call("workspace.read", map[string]any{"view": "receipt", "commandId": "k1", "page": "/Users/me/secret plan"})
	if r.Error == nil || r.Error.Code != jsonrpc.CodeInvalidParams || strings.Contains(string(r.raw), "secret") {
		t.Fatalf("reply = %s", r.raw)
	}
}

// The same command twice returns the current receipt; the same ID with
// another intent is a conflict and leaves the first receipt alone.
func TestACommandSentTwice(t *testing.T) {
	f := newFixture(t)
	gen := f.conversation("c2")
	c := f.open(1 << 20)
	send := workspace.Command{CommandID: "k6", Op: "send", ConversationID: "c2", Generation: gen, Mode: "queue",
		Content: &workspace.Content{Text: "Check the retry limit."}}
	var first, again, read workspace.Receipt
	c.call("workspace.command", send).ok(t, &first)
	if first.State != "accepted" || first.MessageID == "" {
		t.Fatalf("first = %+v", first)
	}
	c.call("workspace.command", send).ok(t, &again)
	if again != first {
		t.Errorf("same intent = %+v, want %+v", again, first)
	}
	other := send
	other.Content = &workspace.Content{Text: "Other"}
	if r := c.call("workspace.command", other); r.conflict() != "command_id_reused" {
		t.Errorf("other intent = %s", r.raw)
	}
	c.call("workspace.read", workspace.Read{View: "receipt", CommandID: "k6"}).ok(t, &read)
	if read != first {
		t.Errorf("receipt after reuse = %+v, want %+v", read, first)
	}
	if r := c.call("workspace.read", workspace.Read{View: "receipt", CommandID: "nope"}); r.Error == nil || r.Error.Code != jsonrpc.CodeNotFound {
		t.Errorf("missing receipt = %s", r.raw)
	}
}

// Commands from many streams at once are ordered by the store's writer:
// of ten edits to one draft revision exactly one applies.
func TestCommandsFromManyStreamsAreOrderedByTheStore(t *testing.T) {
	f := newFixture(t)
	gen := f.conversation("c1")
	var wg sync.WaitGroup
	states := make(chan string, 10)
	for i := range 10 {
		c := f.open(1 << 20)
		wg.Go(func() {
			var r workspace.Receipt
			c.call("workspace.command", workspace.Command{CommandID: "d" + string(rune('a'+i)), Op: "draft.put",
				ConversationID: "c1", Generation: gen, DraftRev: "1", Text: text("edit")}).ok(t, &r)
			states <- r.State
		})
	}
	wg.Wait()
	close(states)
	count := map[string]int{}
	for s := range states {
		count[s]++
	}
	if count["applied"] != 1 || count["refused"] != 9 {
		t.Errorf("states = %v", count)
	}
}

// A stop is answered while a read on the same stream and another stream's
// read are held, and while a third client has stopped reading.
func TestStopNeverWaitsBehindAReadOrASilentClient(t *testing.T) {
	f := newFixture(t)
	gen := f.conversation("c1")
	f.conversation("c2")
	run := startRun(t, f, "c1")
	silent := f.open(1 << 20)
	var cursor string
	var page workspace.Page
	silent.call("workspace.read", workspace.Read{View: "snapshot"}).ok(t, &page)
	cursor = page.Cursor
	silent.call("workspace.follow", workspace.Follow{After: cursor}).ok(t, nil)
	silent.stopReading()

	hold := make(chan struct{})
	entered := make(chan struct{}, 2)
	readHook = func(workspace.Read) { entered <- struct{}{}; <-hold }
	t.Cleanup(func() { readHook = nil })
	c := f.open(1 << 20)
	other := f.open(1 << 20)
	held := []string{c.send("workspace.read", workspace.Read{View: "snapshot"}), other.send("workspace.read", workspace.Read{View: "snapshot"})}
	<-entered
	<-entered
	// Traffic the silent client never reads.
	for i := range 50 {
		var r workspace.Receipt
		other.call("workspace.command", workspace.Command{CommandID: "q" + string(rune('A'+i)), Op: "send", ConversationID: "c2",
			Generation: "g-c2", Mode: "queue", Content: &workspace.Content{Text: "x"}}).ok(t, &r)
	}
	start := time.Now()
	var r workspace.Receipt
	c.call("workspace.command", workspace.Command{CommandID: "stop1", Op: "stop", ConversationID: "c1", Generation: gen,
		RunID: run.ID, RunRev: run.Rev}).ok(t, &r)
	if r.State != "accepted" && r.State != "applied" {
		t.Errorf("stop = %+v", r)
	}
	if d := time.Since(start); d > time.Second {
		t.Errorf("stop took %v", d)
	}
	close(hold)
	c.await(held[0]).ok(t, nil)
	other.await(held[1]).ok(t, nil)
}

// stopReading leaves the stream's frames unread from now on.
func (c *client) stopReading() {
	c.conn.SetReadDeadline(time.Now())
}

func startRun(t *testing.T, f *fixture, conv string) workspace.Run {
	t.Helper()
	err := f.db.RecordReading(context.Background(), store.Reading{ConversationID: conv, Feed: "transcript", Identity: "f-" + conv,
		From: 0, To: 1, Runs: []store.RunUpdate{{Native: "r1", Phase: "running", StartedAt: time.Now()}}})
	if err != nil {
		t.Fatal(err)
	}
	c := f.open(1 << 20)
	items, _ := c.snapshot()
	for _, item := range items {
		if r, ok := item.(*workspace.Run); ok && r.ConversationID == conv {
			return *r
		}
	}
	t.Fatal("no run in the snapshot")
	return workspace.Run{}
}

// A reply lost with its connection does not hold up anything: the command
// is committed, another conversation goes on, and a new stream finds the
// receipt.
func TestALostReplyBlocksNoOtherConversation(t *testing.T) {
	f := newFixture(t)
	g1, g2 := f.conversation("c1"), f.conversation("c2")
	gone := f.open(1 << 20)
	gone.send("workspace.command", workspace.Command{CommandID: "k2", Op: "send", ConversationID: "c1", Generation: g1,
		Mode: "queue", Content: &workspace.Content{Text: "Run the timeout test."}})
	gone.conn.Close()
	c := f.open(1 << 20)
	var r workspace.Receipt
	c.call("workspace.command", workspace.Command{CommandID: "k3", Op: "send", ConversationID: "c2", Generation: g2,
		Mode: "queue", Content: &workspace.Content{Text: "Other"}}).ok(t, &r)
	if r.State != "accepted" {
		t.Errorf("other conversation = %+v", r)
	}
	deadline := time.Now().Add(patience)
	for {
		reply := c.call("workspace.read", workspace.Read{View: "receipt", CommandID: "k2"})
		if reply.Error == nil {
			reply.ok(t, &r)
			if r.State != "accepted" {
				t.Errorf("lost command = %+v", r)
			}
			return
		}
		if reply.Error.Code != jsonrpc.CodeNotFound || time.Now().After(deadline) {
			t.Fatalf("receipt of the lost command = %s", reply.raw)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// A store from another history fences streams opened on the old one.
func TestAStreamOnAReplacedStoreAnswersEpochChanged(t *testing.T) {
	f := newFixture(t)
	c := f.open(1 << 20)
	other, err := store.Open(context.Background(), storeOptions(t.TempDir()))
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	f.srv.Attach(other)
	defer f.srv.Attach(f.db)
	if r := c.call("workspace.read", workspace.Read{View: "receipt", CommandID: "k6"}); r.conflict() != "epoch_changed" {
		t.Errorf("read = %s", r.raw)
	}
	fresh := f.open(1 << 20)
	var page workspace.Page
	fresh.call("workspace.read", workspace.Read{View: "snapshot"}).ok(t, &page)
	if page.Cursor == "" {
		t.Error("no cursor")
	}
}

// A panic in one stream's read answers that call and leaves the others.
func TestAPanicInOneStreamSparesTheOthers(t *testing.T) {
	f := newFixture(t)
	bad, good := f.open(1<<20), f.open(1<<20)
	readHook = func(p workspace.Read) {
		if p.View == "receipt" {
			panic("read fault")
		}
	}
	t.Cleanup(func() { readHook = nil })
	if r := bad.call("workspace.read", workspace.Read{View: "receipt", CommandID: "k"}); r.Error == nil || r.Error.Code != jsonrpc.CodeInternal {
		t.Errorf("panicking read = %s", r.raw)
	}
	var page workspace.Page
	good.call("workspace.read", workspace.Read{View: "snapshot"}).ok(t, &page)
	bad.call("workspace.read", workspace.Read{View: "snapshot"}).ok(t, &page)
}
