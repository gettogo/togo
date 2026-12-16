// Misuse on a negotiated workspace.v1 stream, over the real daemon: the
// daemon must honor the negotiated frame, the open gate and the stream's
// own state against bodies and frames it never expected.
package e2e

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"

	"github.com/gettogo/togo/helper/internal/rpc"
)

// TestStartRefusedWhileNoRoutesAreOffered pins today's daemon behaviour:
// the daemon advertises no delivery routes, so a start is refused with a
// readable reason while every other stream call works.
func TestStartRefusedWhileNoRoutesAreOffered(t *testing.T) {
	h, opened := workspaceReady(t)
	if r, ok := opened["routes"].(json.RawMessage); ok && string(r) != "null" && string(r) != "[]" {
		t.Fatalf("daemon suddenly advertises routes: %s", r)
	}
	h.send(t, `{"jsonrpc":"2.0","id":60,"method":"workspace.command","params":{"commandId":"c-noroute","op":"start","projectId":"p-e2e","agent":"claude","route":"terminal"}}`)
	h.wantErrorData(t, rpc.CodeInvalidParams, "route")
	h.snapshot(t)
}

// cursorOf reads the cursor out of a snapshot reply.
func cursorOf(t *testing.T, page []byte) string {
	t.Helper()
	var r struct {
		Result struct {
			Cursor string `json:"cursor"`
		} `json:"result"`
	}
	if err := json.Unmarshal(page, &r); err != nil || r.Result.Cursor == "" {
		t.Fatalf("snapshot reply carries no cursor: %s", page)
	}
	return r.Result.Cursor
}

// TestCommandTooLargeForTheRecord sends a draft whose text fits the wire
// frame but not the largest record the store can promise to serve whole.
func TestCommandTooLargeForTheRecord(t *testing.T) {
	h, _, conv, gen := workspaceSeeded(t)
	h.send(t, `{"jsonrpc":"2.0","id":40,"method":"workspace.command","params":{"commandId":"c-big","op":"draft.put","conversationId":"`+conv+`","generation":"`+gen+`","draftRev":"2","text":"`+strings.Repeat("a", 1040000)+`"}}`)
	h.wantErrorData(t, rpc.CodeInvalidParams, "too_large")
	// The stream answers the next, honest command normally.
	assertAccepted(t, h.draftPut(t, conv, gen, "2", "Small draft."))
}

// TestWorkspaceCallsBeforeOpen gates on the stream's own open, not on
// negotiation: a negotiated stream that has not opened answers not_ready.
func TestWorkspaceCallsBeforeOpen(t *testing.T) {
	h := startHelperEnv(t)
	h.helloCaps(t, `"workspace.v1"`)
	h.send(t, `{"jsonrpc":"2.0","id":41,"method":"workspace.command","params":{"commandId":"c-x","op":"draft.put","conversationId":"c","generation":"g","draftRev":"1","text":"early"}}`)
	h.wantError(t, rpc.CodeNotReady, "41")
	h.send(t, `{"jsonrpc":"2.0","id":42,"method":"workspace.read","params":{"view":"snapshot"}}`)
	h.wantError(t, rpc.CodeNotReady, "42")
	h.openWorkspace(t, 0)
	h.snapshot(t) // answers whole: the gate was the only thing missing
}

// TestOpenTwiceIsRefused keeps the stream usable at the first frame.
func TestOpenTwiceIsRefused(t *testing.T) {
	h, opened := workspaceReady(t)
	h.send(t, `{"jsonrpc":"2.0","id":43,"method":"workspace.open","params":{"features":[],"maxFrame":1048576}}`)
	h.wantError(t, rpc.CodeInvalidRequest, "43")
	h.frameLimit = opened["maxFrame"].(int)
	h.snapshot(t)
}

// TestWorkspaceUnknownWithoutTheAsk is the v1 side of the switch: a client
// that never offered the capability keeps its v1 stream and gets method
// not found for workspace.*.
func TestWorkspaceUnknownWithoutTheAsk(t *testing.T) {
	h := startHelperEnv(t)
	res, _ := h.helloCaps(t, ``)
	caps, _ := res["capabilities"].([]any)
	for _, c := range caps {
		if c == "workspace.v1" {
			t.Fatalf("daemon offered workspace.v1 to a client that did not ask: %v", caps)
		}
	}
	h.send(t, `{"jsonrpc":"2.0","id":44,"method":"workspace.open","params":{"features":[],"maxFrame":8192}}`)
	h.wantError(t, rpc.CodeMethodNotFound, "44")
	h.send(t, `{"jsonrpc":"2.0","id":45,"method":"agents.list","params":{}}`)
	h.wantResult(t, "45")
}

// TestGarbageFrameAfterOpen proves negotiation and open survive a parse
// error: the next command still gets its receipt.
func TestGarbageFrameAfterOpen(t *testing.T) {
	h, _, conv, gen := workspaceSeeded(t)
	h.send(t, `{"jsonrpc":"2.0","id":46,"method":"workspace.command`)
	h.wantError(t, rpc.CodeParse, "null")
	assertAccepted(t, h.draftPut(t, conv, gen, "2", "After the garbage."))
}

// TestNotificationOnANegotiatedStream: workspace.follow without an id is a
// notification; the stream must answer only the request that follows.
func TestNotificationOnANegotiatedStream(t *testing.T) {
	h, _ := workspaceReady(t)
	h.send(t, `{"jsonrpc":"2.0","method":"workspace.follow","params":{"after":""}}`)
	id := h.nextID()
	h.send(t, `{"jsonrpc":"2.0","id":`+strconv.Itoa(id)+`,"method":"workspace.read","params":{"view":"snapshot"}}`)
	p := h.recv(t) // strict: no event frames can exist on a fresh opened stream
	if !strings.Contains(string(p), `"id":`+strconv.Itoa(id)) || strings.Contains(string(p), `"error"`) {
		t.Fatalf("want the snapshot reply only, got %s", p)
	}
}

// TestBadFrameEndsOnlyItsStream drives two serves over one daemon: the
// oversized frame kills its own connection, nothing else.
func TestBadFrameEndsOnlyItsStream(t *testing.T) {
	a, _, conv, gen := workspaceSeeded(t)
	b := startServeIn(t, a.home)
	_, _ = b.helloCaps(t, `"workspace.v1"`)
	b.openWorkspace(t, 0)
	b.snapshot(t)

	a.sendHeader(t, rpc.MaxFrame+1, []byte(`{"jsonrpc":"2.0","id":51,"method":"agents.list","params":{}}`))
	a.eof(t)

	b.snapshot(t)
	assertAccepted(t, b.draftPut(t, conv, gen, "2", "The other stream lives."))
}

// TestSmallFrameForcesAFollowReset negotiates the protocol floor and then
// writes more record bytes than one frame can batch: the follower is sent
// a reset, never a partial batch, and the snapshot recovers whole.
func TestSmallFrameForcesAFollowReset(t *testing.T) {
	home := homeFor(t)
	// Three conversations: three near-half-frame drafts are three records,
	// and three records will not batch inside one negotiated frame. Three
	// revisions of one conversation would be one record and batch fine.
	convs, gens := make([]string, 0, 3), make([]string, 0, 3)
	for range 3 {
		conv, gen := seedStore(t, home, "the seed draft")
		convs, gens = append(convs, conv), append(gens, gen)
	}
	startDaemon(t, home, switchOn)
	h := startIn(t, home, []string{switchOn})
	h.helloCaps(t, `"workspace.v1"`)
	minFrame := h.floorOf(t)
	opened := h.openWorkspace(t, minFrame)
	if got := opened["maxFrame"]; got != minFrame {
		t.Fatalf("daemon settled %d, wanted the floor %d", got, minFrame)
	}
	h.frameLimit = minFrame

	// Take the cursor before the big drafts: a follow from here has to
	// batch more record bytes than one negotiated frame can carry.
	base := h.snapshot(t)
	text := strings.Repeat("x", minFrame/2)
	assertAccepted(t, h.draftPut(t, convs[0], gens[0], "2", "one "+text))
	assertAccepted(t, h.draftPut(t, convs[1], gens[1], "2", "two "+text))
	assertAccepted(t, h.draftPut(t, convs[2], gens[2], "2", "three "+text))

	h.follow(t, strconv.Quote(cursorOf(t, base)))
	// Nothing of the over-frame backlog arrives as a partial batch
	// before the reset sends the client to re-snapshot; the daemon
	// writes the confirmation before the follower starts, so the reset
	// can only follow it.
	gotReset := false
	for i := 0; i < 12 && !gotReset; i++ {
		ps := string(h.recv(t))
		if strings.Contains(ps, `"reset":"frame_limit"`) {
			gotReset = true
			break
		}
		if strings.Contains(ps, `"put":[{`) {
			t.Fatalf("a partial batch arrived before the reset: %.120s", ps)
		}
	}
	if !gotReset {
		t.Fatal("no frame_limit reset within 12 frames of following an over-frame backlog")
	}
	// every page, not just the first: at the floor three near-half-frame
	// drafts need more than one page.
	pages := h.snapshotPages(t)
	if !strings.Contains(joinPages(pages), "one "+strings.Repeat("x", minFrame/4)) {
		t.Fatal("the recovering snapshot did not carry the first draft's text")
	}
}

// TestFollowerDeliversAWiredDraft watches the other half of the stream:
// a draft written over the wire after following must reach the follower
// as a batch with a cursor to continue from.
func TestFollowerDeliversAWiredDraft(t *testing.T) {
	h, _, conv, gen := workspaceSeeded(t)
	base := h.snapshot(t)
	h.follow(t, jsonString(cursorOf(t, base)))
	assertAccepted(t, h.draftPut(t, conv, gen, "2", "event-please 6f2e"))
	seen := false
	for i := 0; i < 10 && !seen; i++ {
		ps := string(h.recv(t))
		if strings.Contains(ps, `"put":[{`) {
			if !strings.Contains(ps, "event-please 6f2e") {
				t.Fatalf("a batch arrived that did not carry the draft: %.200s", ps)
			}
			if !strings.Contains(ps, `"cursor":`) {
				t.Fatalf("the batch carried no cursor to continue from: %.200s", ps)
			}
			seen = true
		}
	}
	if !seen {
		t.Fatal("the follower never delivered the wired draft")
	}
}

// TestDraftTextRoundTripsExactly writes texts made of bidi marks, combining
// accents, emoji, tabs and shell-hostile punctuation, and requires the
// snapshot to echo each one character for character.
func TestDraftTextRoundTripsExactly(t *testing.T) {
	// The snapshot serves one draft per conversation: its newest revision.
	// Each odd text therefore seeds as its own conversation, written under
	// the lock before any daemon exists, and must come back through the
	// daemon's snapshot character for character.
	home := homeFor(t)
	texts := []string{
		"‮RTL first‏ then normal",
		"co­ord­inated é é",
		"🙂👨‍👩‍👧 family",
		"tab	and  double   space",
		`quote" <tag> & ampersand \ backslash`,
		"   leading and trailing spaces   ",
		"line1\nline2\r\nline3",
	}
	convs := make([]string, len(texts))
	gens := make([]string, len(texts))
	for i, s := range texts {
		convs[i], gens[i] = seedStore(t, home, s)
	}
	startDaemon(t, home, switchOn)
	h := startIn(t, home, []string{switchOn})
	res, _ := h.helloCaps(t, `"workspace.v1"`)
	found := false
	caps, _ := res["capabilities"].([]any)
	for _, c := range caps {
		if c == "workspace.v1" {
			found = true
		}
	}
	if !found {
		t.Fatalf("daemon with the odd drafts did not offer the workspace stream: %v", caps)
	}
	h.openWorkspace(t, 0)
	// One conversation is rewritten through the daemon after open: the
	// snapshot must carry the daemon-written text, not the seed, proving
	// the write path too. The snapshot serves only each conversation's
	// newest revision, so the superseded seed must be gone.
	rewritten := texts[0] + " rewritten over the wire"
	assertAccepted(t, h.draftPut(t, convs[0], gens[0], "2", rewritten))
	want := make([]string, len(texts))
	copy(want, texts)
	want[0] = rewritten
	pages := h.snapshotPages(t)
	all := joinPages(pages)
	for i := range texts {
		got := draftTexts(t, pages, convs[i])
		if len(got) != 1 {
			t.Fatalf("conversation %d holds %d drafts, want 1", i, len(got))
		}
		if got[0] != want[i] {
			t.Fatalf("draft %d came back changed:\nwant %q\ngot  %q", i+1, want[i], got[0])
		}
		if n := strings.Count(all, jsonString(want[i])); n != 1 {
			t.Fatalf("draft %d appears %d times in the snapshot", i, n)
		}
	}
}

// --- helpers local to this file ---

// draftTexts pulls the draft texts for one conversation out of snapshot
// pages, in the order the daemon stored them.
func draftTexts(t *testing.T, pages [][]byte, conv string) []string {
	t.Helper()
	var out []string
	for _, p := range pages {
		var r struct {
			Result struct {
				Items []struct {
					Kind           string `json:"kind"`
					Text           string `json:"text"`
					ConversationID string `json:"conversationId"`
				} `json:"items"`
			} `json:"result"`
		}
		if err := json.Unmarshal(p, &r); err != nil {
			t.Fatalf("snapshot page %q: %v", p, err)
		}
		for _, it := range r.Result.Items {
			if it.Kind == "draft" && it.ConversationID == conv {
				out = append(out, it.Text)
			}
		}
	}
	return out
}

// openFDs counts the daemon's open file descriptors; -1 when the system
// has no lsof or it fails, which skips the gate, never the case.
