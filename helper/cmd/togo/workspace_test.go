package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/daemon"
	"github.com/gettogo/togo/helper/internal/daemon/daemontest"
	"github.com/gettogo/togo/helper/internal/doctor"
	"github.com/gettogo/togo/helper/internal/rpc"
	"github.com/gettogo/togo/helper/internal/sockd"
	"github.com/gettogo/togo/helper/internal/wire"
	"github.com/gettogo/togo/helper/internal/wire/workspace"
	wsrpc "github.com/gettogo/togo/helper/internal/workspace/rpc"
	"github.com/gettogo/togo/helper/internal/workspace/store"
)

const helloOffer = `{"jsonrpc":"2.0","id":1,"method":"hello","params":{"protocol":1,"client":{"name":"test","version":"0"},"capabilities":["workspace.v1"]}}`

// serve with no daemon serves in process, which never offers the workspace.
func TestServeWithoutADaemonOffersNothingNew(t *testing.T) {
	shortHome(t)
	t.Setenv(wsrpc.EnvSwitch, "1")
	var out, errOut bytes.Buffer
	open := `{"jsonrpc":"2.0","id":2,"method":"workspace.open","params":{"features":[],"maxFrame":1048576}}`
	if code := runContext(context.Background(), []string{"serve", "--stdio"}, nil, frames(t, helloOffer, open), &out, &errOut); code != 0 {
		t.Fatalf("code %d: %s", code, &errOut)
	}
	if caps := helloCapabilities(t, &out); !slices.Equal(caps, capabilities) {
		t.Errorf("capabilities = %q, want %q", caps, capabilities)
	}
	raw, err := rpc.ReadFrame(&out)
	if err != nil || !bytes.Contains(raw, []byte(`"error":{"code":-32601,"message":"method not found"}`)) {
		t.Errorf("open in process = %s, %v", raw, err)
	}
}

// runWorkspaceDaemon starts the built daemon for home, with the workspace
// switched on or off, and waits until it answers.
func runWorkspaceDaemon(t *testing.T, home string, on bool) {
	t.Helper()
	runWorkspaceDaemonFrom(t, togoBin, home, on)
}

func runWorkspaceDaemonFrom(t *testing.T, bin, home string, on bool) {
	t.Helper()
	value := ""
	if on {
		value = "1"
	}
	t.Setenv(wsrpc.EnvSwitch, value)
	if _, err := daemon.Start(bin, home); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { daemontest.Stop(t, home) })
	c, err := daemon.Connect(context.Background(), daemon.SocketPath(home), func() error { return nil }, 20*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	c.Close()
}

// rawHello returns the daemon's reply to one hello on a new connection.
func rawHello(t *testing.T, home, hello string) []byte {
	t.Helper()
	c, err := sockd.Dial(context.Background(), daemon.SocketPath(home))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(5 * time.Second))
	if err := rpc.WriteFrame(c, []byte(hello)); err != nil {
		t.Fatal(err)
	}
	raw, err := rpc.ReadFrame(c)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// awaitWorkspace waits until the daemon has opened its store and offers it.
func awaitWorkspace(t *testing.T, home string) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for !bytes.Contains(rawHello(t, home, helloOffer), []byte(`"workspace.v1"`)) {
		if time.Now().After(deadline) {
			t.Fatal("the daemon never offered the workspace")
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func TestTheDaemonOffersTheWorkspaceOnlyWhenSwitchedOn(t *testing.T) {
	home := shortHome(t)
	runWorkspaceDaemon(t, home, false)
	legacyOff := rawHello(t, home, helloRequest)
	time.Sleep(500 * time.Millisecond)
	if bytes.Contains(rawHello(t, home, helloOffer), []byte("workspace.v1")) {
		t.Error("offered while switched off")
	}
	if c := workspaceDoctorCheck(context.Background(), home); c.Status != doctor.StatusNote || !strings.Contains(c.Detail, "no workspace store yet") {
		t.Errorf("doctor with the switch off = %+v", c)
	}
	daemontest.Stop(t, home)
	runWorkspaceDaemon(t, home, true)
	awaitWorkspace(t, home)
	if legacyOn := rawHello(t, home, helloRequest); !bytes.Equal(legacyOn, legacyOff) {
		t.Errorf("a version 1 hello changed:\n got %s\nwant %s", legacyOn, legacyOff)
	}
	if c := workspaceDoctorCheck(context.Background(), home); c.Status != doctor.StatusOK || c.Version != strconv.Itoa(store.SchemaVersion()) || !strings.Contains(c.Detail, "the daemon serves it") {
		t.Errorf("doctor with the workspace served = %+v", c)
	}
}

// wsClient is a workspace client on its own daemon connection.
type wsClient struct {
	t      *testing.T
	c      net.Conn
	id     int
	events []json.RawMessage
	opened workspace.Opened
}

func dialWorkspace(t *testing.T, home string) *wsClient {
	t.Helper()
	c, err := sockd.Dial(context.Background(), daemon.SocketPath(home))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	w := &wsClient{t: t, c: c}
	if err := rpc.WriteFrame(c, []byte(helloOffer)); err != nil {
		t.Fatal(err)
	}
	w.id = 1
	if raw := w.reply("1"); !bytes.Contains(raw, []byte(`"workspace.v1"`)) {
		t.Fatalf("hello = %s", raw)
	}
	w.must(wire.MethodWorkspaceOpen, workspace.Open{Features: []string{}, MaxFrame: rpc.MaxFrame}, &w.opened)
	return w
}

func (w *wsClient) frame() ([]byte, error) {
	return w.frameBy(time.Now().Add(10 * time.Second))
}

// frameBy reads one frame, waiting at most 10 seconds and never past end.
func (w *wsClient) frameBy(end time.Time) ([]byte, error) {
	if limit := time.Now().Add(10 * time.Second); limit.Before(end) {
		end = limit
	}
	w.c.SetReadDeadline(end)
	return rpc.ReadFrame(w.c)
}

// eventsWait bounds a whole wait for events, however many unrelated
// events keep arriving.
const eventsWait = 30 * time.Second

func (w *wsClient) reply(id string) []byte {
	w.t.Helper()
	for {
		raw, err := w.frame()
		if err != nil {
			w.t.Fatalf("waiting for reply %s: %v", id, err)
		}
		var head struct{ ID json.RawMessage }
		json.Unmarshal(raw, &head)
		if len(head.ID) == 0 {
			w.events = append(w.events, raw)
			continue
		}
		if string(head.ID) == id {
			return raw
		}
	}
}

func (w *wsClient) send(method string, params any) string {
	w.t.Helper()
	w.id++
	b, _ := json.Marshal(params)
	frame := fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":%q,"params":%s}`, w.id, method, b)
	if err := rpc.WriteFrame(w.c, []byte(frame)); err != nil {
		w.t.Fatal(err)
	}
	return strconv.Itoa(w.id)
}

func (w *wsClient) must(method string, params, result any) {
	w.t.Helper()
	raw := w.reply(w.send(method, params))
	var r struct {
		Result json.RawMessage
		Error  *rpc.Error
	}
	json.Unmarshal(raw, &r)
	if r.Error != nil {
		w.t.Fatalf("%s = %s", method, raw)
	}
	if result != nil {
		if err := json.Unmarshal(r.Result, result); err != nil {
			w.t.Fatal(err)
		}
	}
}

// follow subscribes from the snapshot's cursor, or from after when given.
func (w *wsClient) follow(after string) string {
	w.t.Helper()
	if after == "" {
		var page workspace.Page
		w.must(wire.MethodWorkspaceRead, workspace.Read{View: "snapshot"}, &page)
		for page.Next != "" {
			cursor := page.Cursor
			w.must(wire.MethodWorkspaceRead, workspace.Read{View: "snapshot", Page: page.Next}, &page)
			page.Cursor = cursor
		}
		after = page.Cursor
	}
	var res workspace.Follow
	w.must(wire.MethodWorkspaceFollow, workspace.Follow{After: after}, &res)
	if res.After != after {
		w.t.Fatalf("follow confirmed %q, asked %q", res.After, after)
	}
	return after
}

// until reads events, each continuing the last, until one carries the
// receipt for command, and returns the cursor reached. A reset fails.
func (w *wsClient) until(cursor, command string) string {
	w.t.Helper()
	end := time.Now().Add(eventsWait)
	for {
		var raw []byte
		if len(w.events) > 0 {
			raw, w.events = w.events[0], w.events[1:]
		} else {
			var err error
			if raw, err = w.frameBy(end); err != nil {
				w.t.Fatalf("waiting for %s after %s: %v", command, cursor, err)
			}
		}
		var n struct{ Params workspace.Event }
		json.Unmarshal(raw, &n)
		if n.Params.Previous != cursor {
			w.t.Fatalf("event %s does not continue %s", raw, cursor)
		}
		cursor = n.Params.Cursor
		if bytes.Contains(raw, []byte(`"kind":"receipt","id":"`+command+`"`)) {
			return cursor
		}
	}
}

// seedConversation writes a conversation into the store before the daemon
// starts, as a source reading would: no route is offered yet, so no client
// can start one.
func seedConversation(t *testing.T, home, id string) workspace.Receipt {
	t.Helper()
	st, err := openWorkspace(context.Background(), home)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	err = st.RecordReading(context.Background(), store.Reading{ConversationID: id, Conversation: &store.ConversationUpdate{
		ProjectID: "p", Title: "Checkout", Agent: "pi", Route: "terminal", Generation: "g-" + id, Availability: "online",
		Actions: map[string]store.Offer{"send": {Available: true}, "queue": {Available: true}}}})
	if err != nil {
		t.Fatal(err)
	}
	return workspace.Receipt{ConversationID: id, Generation: "g-" + id}
}

// Without an offered route, no client can start a conversation.
func startRefused(w *wsClient) {
	w.t.Helper()
	raw := w.reply(w.send(wire.MethodWorkspaceCommand, workspace.Command{CommandID: "s", Op: "start", ProjectID: "p", Agent: "pi", Route: "terminal"}))
	if !bytes.Contains(raw, []byte(`"code":-32602`)) {
		w.t.Errorf("start without an offered route = %s", raw)
	}
}

func putDraft(w *wsClient, id string, conv workspace.Receipt, rev, body string) workspace.Receipt {
	var r workspace.Receipt
	w.must(wire.MethodWorkspaceCommand, workspace.Command{CommandID: id, Op: "draft.put", ConversationID: conv.ConversationID,
		Generation: conv.Generation, DraftRev: rev, Text: &body}, &r)
	return r
}

func daemonPID(t *testing.T, home string) int {
	raw, err := os.ReadFile(daemon.PIDPath(home))
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil {
		t.Fatal(err)
	}
	return pid
}

func waitDaemonGone(t *testing.T, home string) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for daemontest.Running(home) {
		if time.Now().After(deadline) {
			t.Fatal("the daemon kept its lock")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// Two workspace clients and a version 1 client share a daemon that is
// killed and started again. Both workspace clients pick up where they
// were: the same history, the same receipts, and a follower that resumes
// from its last event with nothing missed.
func TestTwoClientsThroughADaemonKilledAndRestarted(t *testing.T) {
	home := shortHome(t)
	conv := seedConversation(t, home, "x1")
	runWorkspaceDaemon(t, home, true)
	awaitWorkspace(t, home)
	a, b := dialWorkspace(t, home), dialWorkspace(t, home)
	startRefused(a)
	legacy := rawHello(t, home, helloRequest)
	from := b.follow("")
	if r := putDraft(a, "x2", conv, "1", "Try the slow link."); r.State != "applied" {
		t.Fatalf("draft = %+v", r)
	}
	cursor := b.until(from, "x2")

	if err := syscall.Kill(daemonPID(t, home), syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	waitDaemonGone(t, home)
	runWorkspaceDaemon(t, home, true)
	awaitWorkspace(t, home)

	a2, b2 := dialWorkspace(t, home), dialWorkspace(t, home)
	if a2.opened.Epoch != a.opened.Epoch || a2.opened.HostID != a.opened.HostID {
		t.Fatalf("history changed across a restart: %+v then %+v", a.opened, a2.opened)
	}
	var receipt workspace.Receipt
	a2.must(wire.MethodWorkspaceRead, workspace.Read{View: "receipt", CommandID: "x2"}, &receipt)
	if receipt.State != "applied" {
		t.Errorf("receipt after restart = %+v", receipt)
	}
	b2.follow(cursor)
	putDraft(a2, "x3", conv, "2", "Second.")
	b2.until(cursor, "x3")
	if got := rawHello(t, home, helloRequest); !bytes.Equal(got, legacy) {
		t.Errorf("version 1 hello changed: %s", got)
	}
}

// local.shutdown, as togo update sends it, lets the follower receive every
// commit before its stream closes, and its cursor resumes on the new daemon.
func TestAnUpdateWhileConnectedDrainsAndResumes(t *testing.T) {
	home := shortHome(t)
	conv := seedConversation(t, home, "u1")
	runWorkspaceDaemon(t, home, true)
	awaitWorkspace(t, home)
	a, b := dialWorkspace(t, home), dialWorkspace(t, home)
	from := b.follow("")
	putDraft(a, "u2", conv, "1", "Before the update.")
	if _, err := daemon.RequestShutdown(context.Background(), daemon.SocketPath(home),
		wire.ShutdownParams{Reason: wire.ShutdownUpgrade, When: wire.ShutdownIdle}); err != nil {
		t.Fatal(err)
	}
	cursor := b.until(from, "u2")
	for {
		raw, err := b.frame()
		if err != nil {
			break
		}
		if bytes.Contains(raw, []byte(`"reset"`)) {
			t.Fatalf("the stream was reset on the way out: %s", raw)
		}
	}
	waitDaemonGone(t, home)
	runWorkspaceDaemon(t, home, true)
	awaitWorkspace(t, home)
	a2, b2 := dialWorkspace(t, home), dialWorkspace(t, home)
	b2.follow(cursor)
	putDraft(a2, "u3", conv, "2", "After the update.")
	b2.until(cursor, "u3")
}

// A client that leaves mid-command leaves its command committed and the
// daemon serving everyone else.
func TestAClientGoneMidCommandLeavesTheDaemonServing(t *testing.T) {
	home := shortHome(t)
	conv := seedConversation(t, home, "g1")
	runWorkspaceDaemon(t, home, true)
	awaitWorkspace(t, home)
	gone := dialWorkspace(t, home)
	body := "Run the timeout test."
	gone.send(wire.MethodWorkspaceCommand, workspace.Command{CommandID: "g2", Op: "send", ConversationID: conv.ConversationID,
		Generation: conv.Generation, Mode: "queue", Content: &workspace.Content{Text: body}})
	gone.c.Close()
	b := dialWorkspace(t, home)
	deadline := time.Now().Add(10 * time.Second)
	for {
		raw := b.reply(b.send(wire.MethodWorkspaceRead, workspace.Read{View: "receipt", CommandID: "g2"}))
		// A seeded conversation has no terminal. Even this refusal must commit.
		if bytes.Contains(raw, []byte(`"state":"refused"`)) && bytes.Contains(raw, []byte("cannot be sent from here yet")) {
			break
		}
		if !bytes.Contains(raw, []byte(`"code":-32001`)) || time.Now().After(deadline) {
			t.Fatalf("receipt = %s", raw)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !daemontest.Running(home) {
		t.Fatal("the daemon stopped")
	}
	logged, _ := os.ReadFile(home + "/log/daemon.log")
	if bytes.Contains(logged, []byte(body)) {
		t.Error("the daemon log holds message text")
	}
}

func TestDoctorDescribesTheWorkspaceStore(t *testing.T) {
	home := shortHome(t)
	t.Setenv(wsrpc.EnvSwitch, "")
	c := workspaceDoctorCheck(context.Background(), home)
	if c.Status != doctor.StatusNote || c.Fix == "" || !strings.Contains(c.Detail, "no workspace store yet") {
		t.Errorf("no store = %+v", c)
	}
	st, err := openWorkspace(context.Background(), home)
	if err != nil {
		t.Fatal(err)
	}
	st.Close()
	c = workspaceDoctorCheck(context.Background(), home)
	if v := strconv.Itoa(store.SchemaVersion()); c.Version != v || !strings.Contains(c.Detail, c.Path) || !strings.Contains(c.Detail, "schema "+v) ||
		!strings.Contains(c.Detail, "the daemon is not running") {
		t.Errorf("closed store = %+v", c)
	}
	os.WriteFile(c.Path, []byte("not a database"), 0o600)
	if c = workspaceDoctorCheck(context.Background(), home); c.Status != doctor.StatusWarn {
		t.Errorf("damaged store = %+v", c)
	}
	if got := workspaceProblem(fmt.Errorf("open: %w", errors.New("x"))); got == "" {
		t.Error("no sentence")
	}
}
