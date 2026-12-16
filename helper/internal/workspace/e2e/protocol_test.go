// Protocol helpers: the framed JSON-RPC wire, the snapshot and follow
// round-trips, and the assertions the cases make over it.
package e2e

import (
	"encoding/json"
	"errors"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/rpc"
)

// hello completes the handshake.
func (h *helper) hello(t *testing.T) {
	t.Helper()
	h.send(t, `{"jsonrpc":"2.0","id":1,"method":"hello","params":{"protocol":1,"client":{"name":"e2e","version":"1"}}}`)
	h.wantResult(t, "1")
}

// startHelperEnv starts serve with extra environment variables, so the
// workspace switch (TOGO_WORKSPACE=1) reaches the daemon serve starts.

// helloCaps greets offering a capability list and returns the result.
func (h *helper) helloCaps(t *testing.T, caps string) (result map[string]any, raw []byte) {
	t.Helper()
	h.send(t, `{"jsonrpc":"2.0","id":1,"method":"hello","params":{"protocol":1,"capabilities":[`+caps+`]}}`)
	p := h.recv(t)
	var r struct {
		ID     json.RawMessage `json:"id"`
		Err    json.RawMessage `json:"error"`
		Result map[string]any  `json:"result"`
	}
	if err := json.Unmarshal(p, &r); err != nil || string(r.ID) != "1" || !isEmpty(r.Err) {
		t.Fatalf("hello(caps %s): %s", caps, p)
	}
	return r.Result, p
}

// openWorkspace runs workspace.open at maxFrame (0 asks for the protocol
// cap) and returns the settled frame size.
// floorOf asks this stream's own daemon to refuse a tiny frame and reads
// the floor out of the refusal: the floor is the daemon's, derived from
// its home and the largest record the protocol can carry, so only the
// daemon that will serve the case can name the right number.

// openWorkspace runs workspace.open at maxFrame (0 asks for the protocol
// cap) and returns the settled frame size.
// floorOf asks this stream's own daemon to refuse a tiny frame and reads
// the floor out of the refusal: the floor is the daemon's, derived from
// its home and the largest record the protocol can carry, so only the
// daemon that will serve the case can name the right number.
func (h *helper) floorOf(t *testing.T) int {
	t.Helper()
	id := h.nextID()
	h.send(t, `{"jsonrpc":"2.0","id":`+strconv.Itoa(id)+`,"method":"workspace.open","params":{"features":["workspace.v1"],"maxFrame":1}}`)
	p, _ := h.drain(t, strconv.Itoa(id))
	m := regexp.MustCompile(`below (\d+)`).FindSubmatch(p)
	if m == nil {
		t.Fatalf("tiny-frame refusal did not name the floor: %s", p)
	}
	n, err := strconv.Atoi(string(m[1]))
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func (h *helper) openWorkspace(t *testing.T, maxFrame int) map[string]any {
	t.Helper()
	f := "1048576"
	if maxFrame > 0 {
		f = strconv.Itoa(maxFrame)
	}
	h.send(t, `{"jsonrpc":"2.0","id":2,"method":"workspace.open","params":{"features":["workspace.v1"],"maxFrame":`+f+`}}`)
	p := h.recv(t)
	var r struct {
		Err    json.RawMessage `json:"error"`
		Result struct {
			HostID   string          `json:"hostId"`
			Epoch    string          `json:"epoch"`
			MaxFrame int             `json:"maxFrame"`
			Routes   json.RawMessage `json:"routes"`
		} `json:"result"`
	}
	if err := json.Unmarshal(p, &r); err != nil || !isEmpty(r.Err) {
		t.Fatalf("workspace.open: %s", p)
	}
	if r.Result.MaxFrame == 0 {
		t.Fatalf("open did not settle a frame: %s", p)
	}
	return map[string]any{"hostId": r.Result.HostID, "epoch": r.Result.Epoch,
		"maxFrame": r.Result.MaxFrame, "routes": r.Result.Routes}
}

// pinnedHomes remembers which pinned directories the current process has
// cleared, keyed by path to the *testing.T that claimed it: -count=2 runs
// each test again with a fresh *testing.T, so the second pass clears too.

// nextID counts request ids per helper; ids are chosen so each test can
// tell at a glance which call a stray answer belongs to.
var idSeq = map[*helper]int{}

func (h *helper) nextID() int {
	idSeq[h] += 10
	return idSeq[h]
}

// command sends one workspace.command and returns the reply payload,
// skipping event frames a follower stream gets between write and receipt.
func (h *helper) command(t *testing.T, params string) []byte {
	t.Helper()
	id := h.nextID()
	h.send(t, `{"jsonrpc":"2.0","id":`+strconv.Itoa(id)+`,"method":"workspace.command","params":`+params+`}`)
	p, _ := h.drain(t, strconv.Itoa(id))
	return p
}

// assertAccepted requires a reply whose receipt the store applied (or
// accepted and queued): the state the daemon promises for a command it kept.
func assertAccepted(t *testing.T, p []byte) []byte {
	t.Helper()
	var r struct {
		Err    json.RawMessage `json:"error"`
		Result struct {
			State string `json:"state"`
		} `json:"result"`
	}
	if err := json.Unmarshal(p, &r); err != nil || !isEmpty(r.Err) || (r.Result.State != "applied" && r.Result.State != "accepted") {
		t.Fatalf("want an applied receipt, got %s", p)
	}
	return p
}

// wantErrorData reads one response requiring the code and a data.reason
// holding want (case-sensitive substring).
func (h *helper) wantErrorData(t *testing.T, code int, want string) []byte {
	t.Helper()
	p := h.recv(t)
	var r struct {
		Error *struct {
			Code int `json:"code"`
			Data struct {
				Reason string `json:"reason"`
			} `json:"data"`
		} `json:"error"`
	}
	if err := json.Unmarshal(p, &r); err != nil || r.Error == nil || r.Error.Code != code {
		t.Fatalf("want error %d, got %s", code, p)
	}
	if !strings.Contains(r.Error.Data.Reason, want) {
		t.Fatalf("want reason containing %q, got %s", want, p)
	}
	return p
}

// snapshot reads one snapshot page whole.
func (h *helper) snapshot(t *testing.T) []byte {
	t.Helper()
	id := h.nextID()
	h.send(t, `{"jsonrpc":"2.0","id":`+strconv.Itoa(id)+`,"method":"workspace.read","params":{"view":"snapshot"}}`)
	return h.wantResult(t, strconv.Itoa(id))
}

// follow starts a subscription after a cursor ("" from the start) and
// returns the id its ack will carry.
func (h *helper) follow(t *testing.T, after string) string {
	t.Helper()
	id := h.nextID()
	h.send(t, `{"jsonrpc":"2.0","id":`+strconv.Itoa(id)+`,"method":"workspace.follow","params":{"after":`+after+`}}`)
	h.wantResult(t, strconv.Itoa(id))
	return strconv.Itoa(id)
}

// snapshotPages walks every snapshot page with the cursors the daemon
// hands back and returns all page payloads.
func (h *helper) snapshotPages(t *testing.T) [][]byte {
	t.Helper()
	p := h.snapshot(t)
	pages := [][]byte{p}
	for {
		var r struct {
			Result struct {
				Next string `json:"next"`
			} `json:"result"`
		}
		if err := json.Unmarshal(p, &r); err != nil || r.Result.Next == "" {
			if err != nil {
				t.Fatalf("snapshot reply %q: %v", p, err)
			}
			return pages
		}
		id := h.nextID()
		h.send(t, `{"jsonrpc":"2.0","id":`+strconv.Itoa(id)+`,"method":"workspace.read","params":{"view":"snapshot","page":`+jsonString(r.Result.Next)+`}}`)
		p = h.wantResult(t, strconv.Itoa(id))
		pages = append(pages, p)
		if len(pages) > 60 {
			t.Fatal("snapshot pages do not end")
		}
	}
}

// draftPut writes a conversation's draft at rev.
func (h *helper) draftPut(t *testing.T, conv, gen, rev, text string) []byte {
	t.Helper()
	return h.command(t, `{"commandId":"c`+rev+`-`+strconv.Itoa(idSeq[h]+10)+`-`+h.cmdNonce+`","op":"draft.put","conversationId":"`+conv+`","generation":"`+gen+`","draftRev":"`+rev+`","text":`+jsonString(text)+`}`)
}

func jsonString(s string) string {
	b, err := json.Marshal(s)
	if err != nil {
		panic(err)
	}
	return string(b)
}

// shutdownDaemon asks the home's daemon to exit when idle and waits for its
// socket to fall silent.

// send writes one frame.
func (h *helper) send(t *testing.T, payload string) {
	t.Helper()
	if err := rpc.WriteFrame(h.in, []byte(payload)); err != nil {
		t.Fatalf("write frame: %v", err)
	}
}

// sendHeader writes just a frame header claiming size more, then body bytes.
func (h *helper) sendHeader(t *testing.T, size uint32, body []byte) {
	t.Helper()
	var hdr [4]byte
	hdr[0], hdr[1], hdr[2], hdr[3] = byte(size>>24), byte(size>>16), byte(size>>8), byte(size)
	if _, err := h.in.Write(append(hdr[:], body...)); err != nil {
		t.Fatalf("write sized frame: %v", err)
	}
}

// recv reads one response frame, failing the test when none arrives.
func (h *helper) recv(t *testing.T) []byte {
	t.Helper()
	if len(h.pend) > 0 {
		p := h.pend[0]
		h.pend = h.pend[1:]
		return p
	}
	return h.recvSocket(t)
}

// recvSocket reads the next frame straight off the stream.
func (h *helper) recvSocket(t *testing.T) []byte {
	t.Helper()
	type got struct {
		p   []byte
		err error
	}
	ch := make(chan got, 1)
	go func() {
		p, err := rpc.ReadFrame(h.out)
		ch <- got{p, err}
	}()
	select {
	case g := <-ch:
		if g.err != nil {
			t.Fatalf("read frame: %v", g.err)
		}
		if h.frameLimit > 0 && len(g.p) > h.frameLimit {
			t.Fatalf("frame of %d bytes exceeds the negotiated %d", len(g.p), h.frameLimit)
		}
		return g.p
	case <-time.After(30 * time.Second):
		t.Fatal("no frame within 30s")
	}
	return nil
}

// checkStray fails the case when a frame answers some other request id:
// frames with no id (notifications, and the answers to malformed calls,
// which echo a null id) are fair game between awaited replies, but a
// reply addressed to an id the helper never sent - or already collected -
// means the stream is answering someone else's conversation.

// checkStray fails the case when a frame answers some other request id:
// frames with no id (notifications, and the answers to malformed calls,
// which echo a null id) are fair game between awaited replies, but a
// reply addressed to an id the helper never sent - or already collected -
// means the stream is answering someone else's conversation.
func (h *helper) checkStray(t *testing.T, p []byte, id string) {
	t.Helper()
	var m struct {
		ID json.RawMessage `json:"id"`
	}
	if json.Unmarshal(p, &m) != nil {
		return
	}
	s := string(m.ID)
	if s == "" || s == "null" || s == id {
		return
	}
	t.Fatalf("a reply to id %s arrived while waiting for id %s: %s", s, id, p)
}

// expectSilence requires the stream to stay quiet for the whole budget:
// the proof that a notification earns no answer.
func (h *helper) expectSilence(t *testing.T, budget time.Duration) {
	t.Helper()
	deadline := time.Now().Add(budget)
	for {
		left := time.Until(deadline)
		if left <= 0 {
			return
		}
		if err := h.out.SetReadDeadline(time.Now().Add(left)); err != nil {
			t.Fatal(err)
		}
		p, err := rpc.ReadFrame(h.out)
		if err != nil {
			h.out.SetReadDeadline(time.Time{})
			if errors.Is(err, os.ErrDeadlineExceeded) {
				return // the quiet we asked for
			}
			t.Fatalf("reading after a notification: %v", err)
		}
		h.out.SetReadDeadline(time.Time{})
		if !strings.Contains(string(p), `"method"`) {
			t.Fatalf("a notification was answered: %s", p)
		}
	}
}

// drain reads frames until the reply for this id arrives, collecting the
// workspace.event notifications that come between (a running stream gets
// events unasked for: drafts and conversations move while commands run).
func (h *helper) drain(t *testing.T, id string) (resp []byte, events [][]byte) {
	t.Helper()
	matches := func(p []byte) bool {
		var m struct {
			ID json.RawMessage `json:"id"`
		}
		return json.Unmarshal(p, &m) == nil && string(m.ID) == id
	}
	for {
		// Buffered frames stay buffered: scanning them in place (never
		// re-queuing) is what keeps a stream full of events from spinning.
		for i, p := range h.pend {
			if matches(p) {
				h.pend = append(append([][]byte(nil), h.pend[:i]...), h.pend[i+1:]...)
				return p, events
			}
			h.checkStray(t, p, id)
		}
		p := h.recvSocket(t)
		if matches(p) {
			return p, events
		}
		h.checkStray(t, p, id)
		h.pend = append(h.pend, p) // recoverable later through recv
		events = append(events, p)
	}
}

// wantError reads one response and requires exactly this error code, with
// id echoing want (pass "null" for id-less failures).
func (h *helper) wantError(t *testing.T, code int, want string) {
	t.Helper()
	p := h.recv(t)
	var r struct {
		ID    json.RawMessage `json:"id"`
		Error *struct {
			Code int `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(p, &r); err != nil {
		t.Fatalf("reply %q: %v", p, err)
	}
	if r.Error == nil || r.Error.Code != code {
		t.Fatalf("want error %d, got %s", code, p)
	}
	if string(r.ID) != want {
		t.Fatalf("want id %s, got %s", want, p)
	}
}

// wantResult reads frames until the reply for this id and requires a plain
// result on it, ignoring events that arrive in between.
func (h *helper) wantResult(t *testing.T, want string) []byte {
	t.Helper()
	p, _ := h.drain(t, want)
	var r struct {
		Err    json.RawMessage `json:"error"`
		Result json.RawMessage `json:"result"`
	}
	if err := json.Unmarshal(p, &r); err != nil {
		t.Fatalf("reply %q: %v", p, err)
	}
	if isEmpty(r.Result) || !isEmpty(r.Err) {
		t.Fatalf("want result for id %s, got %s", want, p)
	}
	return p
}

// closeIn half-closes the request side: the helper sees EOF on stdin.
func (h *helper) closeIn() { h.raw.Close() }

// waitExit waits for the child to exit on its own and reports whether it
// did; a hang is ended with SIGKILL and reported as still-running.
func (h *helper) waitExit() bool {
	done := make(chan error, 1)
	go func() { done <- h.cmd.Wait() }()
	select {
	case <-done:
		return true
	case <-time.After(10 * time.Second):
		h.cmd.Process.Kill()
		<-done
		return false
	}
}

// eof reports whether the reply stream has ended without another frame.
func (h *helper) eof(t *testing.T) {
	t.Helper()
	type got struct {
		err error
	}
	ch := make(chan got, 1)
	go func() {
		_, err := rpc.ReadFrame(h.out)
		ch <- got{err}
	}()
	select {
	case g := <-ch:
		if g.err == nil {
			t.Fatal("want stream end, got another frame")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("stream neither ended nor answered within 10s")
	}
}

func isEmpty(m json.RawMessage) bool { return len(m) == 0 || string(m) == "null" }

func joinPages(pages [][]byte) string {
	var b strings.Builder
	for _, p := range pages {
		b.Write(p)
		b.WriteByte('\n')
	}
	return b.String()
}
