package rpc

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	jsonrpc "github.com/gettogo/togo/helper/internal/rpc"
	"github.com/gettogo/togo/helper/internal/wire/workspace"
	"github.com/gettogo/togo/helper/internal/workspace/store"
)

// Two follows sent together leave one subscription: each event arrives
// once, and nothing outlives the connection.
func TestOverlappingFollowsLeaveOneSubscription(t *testing.T) {
	f := newFixture(t)
	gen := f.conversation("c1")
	c := f.open(1 << 20)
	p := workspace.Follow{After: c.cursor()}
	a, b := c.send("workspace.follow", p), c.send("workspace.follow", p)
	c.await(a).ok(t, nil)
	c.await(b).ok(t, nil)
	c.call("workspace.command", queue("k1", "c1", gen, "hello")).ok(t, nil)
	first := c.event()
	select {
	case second := <-c.events:
		t.Errorf("an event arrived twice: %s then %s", first, second)
	case <-time.After(200 * time.Millisecond):
	}
	c.conn.Close()
	<-c.served
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	f.srv.Shutdown(ctx)
	if ctx.Err() != nil {
		t.Error("a follower outlived its connection")
	}
}

// rawOpen opens a stream whose replies the test reads itself.
func rawOpen(t *testing.T, f *fixture) *client {
	t.Helper()
	c := f.dial(false)
	c.send("hello", map[string]any{"protocol": 1, "client": map[string]string{"name": "t", "version": "1"}, "capabilities": []string{"workspace.v1"}})
	if _, err := jsonrpc.ReadFrame(c.conn); err != nil {
		t.Fatal(err)
	}
	c.send("workspace.open", workspace.Open{Features: []string{}, MaxFrame: minFrame})
	if _, err := jsonrpc.ReadFrame(c.conn); err != nil {
		t.Fatal(err)
	}
	return c
}

func committed(t *testing.T, f *fixture, id string) bool {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := f.db.ReadReceipt(context.Background(), id); err == nil {
			return true
		}
		time.Sleep(5 * time.Millisecond)
	}
	return false
}

// A stop behind a reply the client has not read commits at once; only its
// receipt waits for the client.
func TestAStopCommitsBehindAnUnreadReply(t *testing.T) {
	f := newFixture(t)
	gen := f.conversation("c1")
	run := startRun(t, f, "c1")
	c := rawOpen(t, f)
	c.send("workspace.read", workspace.Read{View: "snapshot"})
	time.Sleep(50 * time.Millisecond)
	c.send("workspace.command", workspace.Command{CommandID: "x", Op: "stop", ConversationID: "c1", Generation: gen, RunID: run.ID, RunRev: run.Rev})
	if !committed(t, f, "x") {
		t.Error("the stop waited for the client to read")
	}
	c.conn.Close()
	<-c.served
}

// Shutdown waits, within its deadline, until a committed command's reply
// is written.
func TestShutdownWaitsForACommandsReply(t *testing.T) {
	f := newFixture(t)
	gen := f.conversation("c1")
	c := rawOpen(t, f)
	c.send("workspace.command", queue("k1", "c1", gen, "hi"))
	if !committed(t, f, "k1") {
		t.Fatal("not committed")
	}
	done := make(chan struct{})
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		f.srv.Shutdown(ctx)
		close(done)
	}()
	select {
	case <-done:
		t.Fatal("shutdown returned before the reply was written")
	case <-time.After(200 * time.Millisecond):
	}
	if raw, err := jsonrpc.ReadFrame(c.conn); err != nil || !strings.Contains(string(raw), `"state":"accepted"`) {
		t.Fatalf("reply = %s, %v", raw, err)
	}
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("shutdown went on waiting after the reply")
	}
	c.conn.Close()
}

// No reply, not even an error, goes past the agreed frame, whatever the id.
func TestNoReplyPassesTheFrameWhateverTheID(t *testing.T) {
	f := newFixture(t)
	c := rawOpen(t, f)
	for _, n := range []int{20, jsonrpc.MaxOptionalID / 6, minFrame / 6} {
		id := `"` + strings.Repeat("<", n) + `"`
		frame := `{"jsonrpc":"2.0","id":` + id + `,"method":"workspace.read","params":{"view":"snapshot"}}`
		if err := jsonrpc.WriteFrame(c.conn, []byte(frame)); err != nil {
			t.Fatal(err)
		}
		c.conn.SetReadDeadline(time.Now().Add(2 * time.Second))
		raw, err := jsonrpc.ReadFrame(c.conn)
		if err != nil || len(raw) > minFrame || !json.Valid(raw) {
			t.Fatalf("id of %d: %d bytes, %v", n, len(raw), err)
		}
	}
	c.conn.Close()
}

// A command whose record could not be shown is refused before it commits,
// and a record already stored that does not fit is sent marked unreadable
// rather than blocking the snapshot.
func TestARecordThatCannotBeShownIsRefusedOrMarked(t *testing.T) {
	f := newFixture(t)
	gen := f.conversation("c1")
	c := f.open(1 << 20)
	// Sent unescaped, as a client may; stored records are escaped.
	big := strings.Repeat("<", 180000)
	for _, field := range []string{"text", "replyTo", "commandId", "conversationId"} {
		fields := map[string]string{"commandId": "a", "op": "draft.put", "conversationId": "c1", "generation": gen, "draftRev": "1", "text": "x"}
		fields[field] = big
		var params strings.Builder
		params.WriteString("{")
		for k, v := range fields {
			if params.Len() > 1 {
				params.WriteString(",")
			}
			params.WriteString(`"` + k + `":"` + v + `"`)
		}
		params.WriteString("}")
		id := c.send("workspace.command", json.RawMessage(params.String()))
		if r := c.await(id); r.Error == nil || r.Error.Code != jsonrpc.CodeInvalidParams || !strings.Contains(string(r.raw), `"too_large"`) {
			t.Errorf("oversized %s = %.200s", field, r.raw)
		}
	}
	if committed(t, f, "a") {
		t.Fatal("a refused command was stored")
	}
	// Written below this layer, as an older helper could have.
	if _, err := f.db.Accept(context.Background(), principal, "old", mustIntent(t, workspace.Command{CommandID: "old",
		Op: "draft.put", ConversationID: "c1", Generation: gen, DraftRev: "1", Text: &big})); err != nil {
		t.Fatal(err)
	}
	items, _ := c.snapshot()
	var marked bool
	for _, item := range items {
		if u, ok := item.(*workspace.Unreadable); ok && u.Kind == "draft" && u.ID == "c1" {
			marked = true
		}
	}
	if !marked {
		t.Error("the oversized draft was not sent marked")
	}
	if got := c.maxSize(); got > 1<<20 {
		t.Errorf("frame of %d bytes", got)
	}
}

// Only an advertised route may start; a start accepted earlier keeps its
// receipt after the route has gone.
func TestOnlyAnOfferedRouteStarts(t *testing.T) {
	f := routedFixture(t)
	c := f.open(1 << 20)
	start := workspace.Command{CommandID: "s1", Op: "start", ProjectID: "p", Agent: "pi", Route: "terminal"}
	var first workspace.Receipt
	c.call("workspace.command", start).ok(t, &first)
	other := workspace.Command{CommandID: "s2", Op: "start", ProjectID: "p", Agent: "claude", Route: "terminal"}
	if r := c.call("workspace.command", other); r.Error == nil || r.Error.Code != jsonrpc.CodeInvalidParams {
		t.Errorf("unoffered route = %s", r.raw)
	}
	if committed(t, f, "s2") {
		t.Error("an unoffered start was stored")
	}
	f.srv.routes = []workspace.Route{}
	var again workspace.Receipt
	c.call("workspace.command", start).ok(t, &again)
	if again != first {
		t.Errorf("retry = %+v, want %+v", again, first)
	}
}

// Once the agent ends, refuse new sends. Replaying an accepted send
// returns the same message with the current reason it must wait.
func TestOnlyAnOfferedActionIsAccepted(t *testing.T) {
	f := newFixture(t)
	gen := f.conversation("c1")
	c := f.open(1 << 20)
	queue := workspace.Command{CommandID: "k1", Op: "send", ConversationID: "c1", Generation: gen, Mode: "queue",
		Content: &workspace.Content{Text: "go"}}
	var first workspace.Receipt
	c.call("workspace.command", queue).ok(t, &first)
	if first.ID != queue.CommandID || first.MessageID == "" || first.State != "accepted" ||
		first.Rev != "1" || first.HoldReason != "" {
		t.Fatalf("offered queue = %+v", first)
	}
	if err := f.db.RecordReading(context.Background(), store.Reading{ConversationID: "c1",
		Conversation: &store.ConversationUpdate{Availability: "ended"}}); err != nil {
		t.Fatal(err)
	}
	var refused workspace.Receipt
	c.call("workspace.command", workspace.Command{CommandID: "k2", Op: "send", ConversationID: "c1", Generation: gen,
		Mode: "queue", Content: &workspace.Content{Text: "again"}}).ok(t, &refused)
	if refused.State != "refused" || refused.Reason != "the agent has ended" {
		t.Errorf("send to an ended agent = %+v", refused)
	}
	var again workspace.Receipt
	c.call("workspace.command", queue).ok(t, &again)
	want := first
	want.Rev, want.HoldReason = "2", "input_unavailable"
	if again != want {
		t.Errorf("retry = %+v, want %+v", again, want)
	}
}

// Open, read and follow take exactly the fields the contract names.
func TestOpenReadAndFollowRefuseMissingAndNullFields(t *testing.T) {
	f := newFixture(t)
	for _, params := range []string{`{"maxFrame":1048576}`, `{"features":[],"maxFrame":null}`, `{"features":null,"maxFrame":1048576}`, `{"features":[""],"maxFrame":1048576}`} {
		c := f.dial(true)
		c.hello(true)
		if r := c.call("workspace.open", json.RawMessage(params)); r.Error == nil || r.Error.Code != jsonrpc.CodeInvalidParams {
			t.Errorf("open %s = %s", params, r.raw)
		}
	}
	c := f.open(1 << 20)
	for method, params := range map[string]string{
		"workspace.read":   `{"view":"snapshot","page":null}`,
		"workspace.follow": `{"after":null}`,
	} {
		if r := c.call(method, json.RawMessage(params)); r.Error == nil || r.Error.Code != jsonrpc.CodeInvalidParams {
			t.Errorf("%s %s = %s", method, params, r.raw)
		}
	}
	if r := c.call("workspace.command", map[string]any{"op": "draft.put", "commandId": "k", "conversationId": "c1", "generation": "g", "draftRev": "1", "text": "new", "requestId": "x"}); r.Error == nil || r.Error.Code != jsonrpc.CodeInvalidParams {
		t.Errorf("draft.put with requestId = %s", r.raw)
	}
	_ = fmt.Sprint
}

func mustIntent(t *testing.T, c workspace.Command) store.Intent {
	t.Helper()
	in, err := store.IntentFrom(c)
	if err != nil {
		t.Fatal(err)
	}
	return in
}

// A commit that lands after a follower's last read and before shutdown asks
// it to finish is still delivered. Both wake the follower at once, so one
// round could pass by luck.
func TestACommitJustBeforeShutdownIsDelivered(t *testing.T) {
	t.Cleanup(func() { idleHook = nil })
	for range 12 {
		f := newFixture(t)
		gen := f.conversation("c1")
		c := f.open(1 << 20)
		idle, hold := make(chan struct{}), make(chan struct{})
		var once sync.Once
		idleHook = func() { once.Do(func() { close(idle); <-hold }) }
		c.call("workspace.follow", workspace.Follow{After: c.cursor()}).ok(t, nil)
		<-idle
		c.call("workspace.command", queue("k1", "c1", gen, "hello")).ok(t, nil)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		done := make(chan struct{})
		go func() { f.srv.Shutdown(ctx); close(done) }()
		draining(t, f)
		close(hold)
		<-done
		cancel()
		select {
		case <-c.events:
		case <-time.After(time.Second):
			t.Fatal("shutdown dropped the last commit")
		}
		c.conn.Close()
		<-c.served
	}
}

// draining waits until shutdown has asked every follower to finish.
func draining(t *testing.T, f *fixture) {
	t.Helper()
	f.srv.mu.Lock()
	defer f.srv.mu.Unlock()
	for _, st := range f.srv.streams {
		st.mu.Lock()
		fl := st.follower
		st.mu.Unlock()
		if fl == nil {
			continue
		}
		f.srv.mu.Unlock()
		select {
		case <-fl.drain:
		case <-time.After(5 * time.Second):
			t.Error("shutdown never reached the follower")
		}
		f.srv.mu.Lock()
	}
}
