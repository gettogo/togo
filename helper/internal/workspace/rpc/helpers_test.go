package rpc

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	jsonrpc "github.com/gettogo/togo/helper/internal/rpc"
	"github.com/gettogo/togo/helper/internal/wire/workspace"
	"github.com/gettogo/togo/helper/internal/workspace/store"
)

var baseCaps = []string{"session.v1", "agents.v1", "fs.v1", "capture.v1"}

const patience = 5 * time.Second

// unknown answers every call outside the workspace as an unknown method.
type unknown struct{}

func (unknown) Handle(context.Context, string, json.RawMessage) (any, *jsonrpc.Error) {
	return nil, jsonrpc.NewError(jsonrpc.CodeMethodNotFound, nil)
}

type fixture struct {
	t   *testing.T
	srv *Server
	db  *store.Store
	dir string
}

func storeOptions(dir string) store.Options {
	var n atomic.Int64
	return store.Options{
		Dir: dir, HostID: "h1", Now: time.Now, BusyTimeout: time.Second,
		NewID: func() string {
			return "i" + strconv.FormatInt(n.Add(1), 10) + "-" + strconv.FormatInt(time.Now().UnixNano(), 36)
		},
	}
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	dir := t.TempDir()
	db, err := store.Open(context.Background(), storeOptions(dir))
	if err != nil {
		t.Fatal(err)
	}
	srv := New(Options{Logf: t.Logf})
	srv.Attach(db)
	t.Cleanup(func() {
		// End the server the way the daemon does (the Drain hook in
		// cmd/togo/daemon.go): bounded Shutdown first, so running commands
		// answer and every follower delivers its last batch, then Close.
		// Closing straight away lets a follower keep writing — and logging
		// through t.Logf — after the test has ended, which the race
		// detector reports. The bound keeps a stuck follower from hanging
		// the whole suite: the daemon gives 2s in production
		// (workspaceDrainWait); tests get more headroom because they run
		// under -race on loaded runners, and a timeout fails the test
		// instead of passing silently.
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		srv.Shutdown(ctx)
		if ctx.Err() != nil {
			t.Errorf("shutdown did not drain within 5s: a command or follower is stuck")
		}
		srv.Close()
	})
	return &fixture{t: t, srv: srv, db: db, dir: dir}
}

func (f *fixture) info() jsonrpc.HelperInfo {
	return jsonrpc.HelperInfo{Version: "2.0", OS: "linux", Arch: "amd64", Hostname: "studio",
		Capabilities: baseCaps, Optional: []jsonrpc.Optional{f.srv.Optional()}}
}

// conversation makes an online terminal conversation and returns its
// generation.
func (f *fixture) conversation(id string) string {
	f.t.Helper()
	err := f.db.RecordReading(context.Background(), store.Reading{ConversationID: id, Conversation: &store.ConversationUpdate{
		ProjectID: "p", Title: "Checkout", Agent: "pi", Route: "terminal", Generation: "g-" + id, Availability: "online",
		Actions: map[string]store.Offer{"send": {Available: true}, "queue": {Available: true}, "answer": {Available: true},
			"stop": {Available: true}}}})
	if err != nil {
		f.t.Fatal(err)
	}
	return "g-" + id
}

// client is a test peer on one stream. A reader routes replies by id and
// keeps notifications in order, unless the client was made not to read.
type client struct {
	t      *testing.T
	conn   net.Conn
	served chan error
	nextID atomic.Int64

	mu      sync.Mutex
	replies map[string]chan json.RawMessage
	events  chan json.RawMessage
	sizes   []int
	order   []string
}

func (f *fixture) dial(reading bool) *client {
	f.t.Helper()
	server, peer := net.Pipe()
	c := &client{t: f.t, conn: peer, served: make(chan error, 1), replies: map[string]chan json.RawMessage{},
		events: make(chan json.RawMessage, 100000)}
	go func() {
		c.served <- jsonrpc.Serve(context.Background(), server, server, f.srv.Wrap(unknown{}), f.info())
	}()
	f.t.Cleanup(func() { peer.Close(); server.Close() })
	if reading {
		go c.read()
	}
	return c
}

func (c *client) read() {
	for {
		raw, err := jsonrpc.ReadFrame(c.conn)
		if err != nil {
			close(c.events)
			return
		}
		var head struct {
			ID json.RawMessage `json:"id"`
		}
		json.Unmarshal(raw, &head)
		c.mu.Lock()
		c.sizes = append(c.sizes, len(raw))
		c.order = append(c.order, string(head.ID))
		if len(head.ID) == 0 {
			c.mu.Unlock()
			c.events <- raw
			continue
		}
		ch := c.reply(string(head.ID))
		c.mu.Unlock()
		ch <- raw
	}
}

func (c *client) reply(id string) chan json.RawMessage {
	ch := c.replies[id]
	if ch == nil {
		ch = make(chan json.RawMessage, 1)
		c.replies[id] = ch
	}
	return ch
}

// send writes a call and returns its id.
func (c *client) send(method string, params any) string {
	c.t.Helper()
	id := strconv.FormatInt(c.nextID.Add(1), 10)
	// Unescaped, as a client may send it: the helper must measure what it
	// stores and sends, not what it received.
	var buf strings.Builder
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(params); err != nil {
		c.t.Fatal(err)
	}
	frame := fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"method":%q,"params":%s}`, id, method, strings.TrimSpace(buf.String()))
	if err := jsonrpc.WriteFrame(c.conn, []byte(frame)); err != nil {
		c.t.Fatalf("write %s: %v", method, err)
	}
	return id
}

// await returns the reply to id.
func (c *client) await(id string) reply {
	c.t.Helper()
	c.mu.Lock()
	ch := c.reply(id)
	c.mu.Unlock()
	select {
	case raw := <-ch:
		var r reply
		if err := json.Unmarshal(raw, &r); err != nil {
			c.t.Fatalf("reply %s: %v", raw, err)
		}
		r.raw = raw
		return r
	case <-time.After(patience):
		c.t.Fatalf("no reply to call %s", id)
		return reply{}
	}
}

func (c *client) call(method string, params any) reply {
	c.t.Helper()
	return c.await(c.send(method, params))
}

type reply struct {
	Result json.RawMessage
	Error  *jsonrpc.Error
	raw    json.RawMessage
}

func (r reply) ok(t *testing.T, v any) {
	t.Helper()
	if r.Error != nil {
		t.Fatalf("error reply %s", r.raw)
	}
	if v != nil {
		if err := json.Unmarshal(r.Result, v); err != nil {
			t.Fatalf("result %s: %v", r.Result, err)
		}
	}
}

func (r reply) conflict() string {
	if r.Error == nil || r.Error.Code != jsonrpc.CodeConflict {
		return ""
	}
	data, _ := json.Marshal(r.Error.Data)
	var d struct{ Reason string }
	json.Unmarshal(data, &d)
	return d.Reason
}

func (c *client) hello(offer bool) []string {
	c.t.Helper()
	caps := []string{}
	if offer {
		caps = []string{"workspace.v1"}
	}
	var res struct{ Capabilities []string }
	c.call("hello", map[string]any{"protocol": 1, "client": map[string]string{"name": "phone", "version": "2.0"}, "capabilities": caps}).ok(c.t, &res)
	return res.Capabilities
}

// open negotiates and opens the workspace at the given frame size.
func (f *fixture) open(maxFrame int) *client {
	f.t.Helper()
	c := f.dial(true)
	c.hello(true)
	c.call("workspace.open", workspace.Open{Features: []string{}, MaxFrame: maxFrame}).ok(f.t, nil)
	return c
}

// event returns the next notification's params.
func (c *client) event() json.RawMessage {
	c.t.Helper()
	select {
	case raw, ok := <-c.events:
		if !ok {
			c.t.Fatal("stream ended while waiting for an event")
		}
		var n struct {
			Method string
			Params json.RawMessage
		}
		json.Unmarshal(raw, &n)
		if n.Method != "workspace.event" {
			c.t.Fatalf("notification %s", raw)
		}
		return n.Params
	case <-time.After(patience):
		c.t.Fatal("no event")
		return nil
	}
}

// eventUntil reads events until one names the record kind and id, and
// returns the cursors it passed, checking that each continues the last.
func (c *client) eventUntil(after, kind, id string) string {
	c.t.Helper()
	cursor := after
	for {
		var ev workspace.Event
		raw := c.event()
		if err := json.Unmarshal(raw, &ev); err != nil {
			c.t.Fatal(err)
		}
		if ev.Previous != cursor {
			c.t.Fatalf("event %s does not continue %s", raw, cursor)
		}
		cursor = ev.Cursor
		for _, item := range ev.Put {
			b, _ := json.Marshal(item)
			if strings.Contains(string(b), `"kind":"`+kind+`"`) && strings.Contains(string(b), `"id":"`+id+`"`) {
				return cursor
			}
		}
	}
}

// snapshot reads every page and returns the items and the shared cursor.
func (c *client) snapshot() (workspace.Items, string) {
	c.t.Helper()
	var all workspace.Items
	read := workspace.Read{View: "snapshot"}
	cursor := ""
	for {
		var page workspace.Page
		c.call("workspace.read", read).ok(c.t, &page)
		if cursor != "" && page.Cursor != cursor {
			c.t.Fatalf("pages of one snapshot have cursors %s and %s", cursor, page.Cursor)
		}
		cursor = page.Cursor
		all = append(all, page.Items...)
		if page.Next == "" {
			return all, cursor
		}
		read.Page = page.Next
	}
}

func text(s string) *string { return &s }
