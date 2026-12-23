package terminal

import (
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/engine"
	"github.com/gettogo/togo/helper/internal/session"
	"github.com/gettogo/togo/helper/internal/wire"
)

// publishCodex hands the Terminal one Codex batch for a session's chat
// and waits until it is written.
func publishCodex(r *rig, s, native string, gen uint64, items ...harness.Item) {
	r.mu.Lock()
	run := r.info[s].Run // the start the engine serves, as started set it
	r.mu.Unlock()
	r.term.Published(engine.Published{Session: s, Run: run, Adapter: "codex", Conversation: native, Named: native != "", Generation: gen,
		Mapped: true, Status: &harness.StatusBlock{Model: "m"}, Items: items})
	r.flush()
}

// An approval renewed with as many choices as before, but other ones,
// is renewed in the record: its choices, and whether it can be answered.
func TestARenewalWithOtherChoicesIsRecorded(t *testing.T) {
	var renewed atomic.Bool
	pending := func(string) ([]wire.Approval, bool) {
		// An ask a hook waits on: answered from here once it can be.
		a := wire.Approval{RequestID: "a1", Title: "Permission", Agent: "codex", Source: wire.SourceAsk, CreatedAt: t0}
		if !renewed.Load() {
			no := false
			a.Answerable = &no
		} else {
			a.Options = []wire.Option{{N: 1, Label: "Allow"}}
		}
		return []wire.Approval{a}, true
	}
	r := newRig(t, t.TempDir(), Options{Pending: pending})
	defer r.close()
	r.session("s1", "codex", "/w", 4)
	publishCodex(r, "s1", "n", 0)
	before := openIn(read(t, r.st))
	if len(before) != 1 {
		t.Fatalf("open %v", before)
	}
	renewed.Store(true)
	publishCodex(r, "s1", "n", 0)
	q := read(t, r.st).requests[before[0]]
	b, _ := r.term.Bind(t.Context(), ConversationID(host, "s1", "n"))
	if q == nil || q.Choices[0].ID != "1" || b.Unanswerable["a1"] != "" {
		t.Fatalf("after the renewal: choices %v, unanswerable %v", q.Choices, b.Unanswerable)
	}
}

// A request asked long before a restart, further back than any page of
// history, is read back by the next helper, and closed once the agent no
// longer waits on it.
func TestARequestFarBackIsReadBackAfterARestart(t *testing.T) {
	dir := t.TempDir()
	l := &live{}
	q := question("q", "turn")
	l.set(true, engine.Waiting{Session: "s1", Conversation: "n", Named: true, Requests: []engine.WaitingRequest{{ID: "q", Item: q}}})
	r := newRig(t, dir, Options{Waiting: l.waiting})
	r.session("s1", "codex", "/w", 4)
	publishCodex(r, "s1", "n", 0, q)
	var later []harness.Item
	for i := 0; i < 2005; i++ {
		later = append(later, harness.Item{ID: fmt.Sprint("m", i), Kind: harness.KindAssistant, At: t0, Assistant: &harness.TextBody{Text: "message"}})
	}
	publishCodex(r, "s1", "n", 0, later...)
	if len(openIn(read(t, r.st))) != 1 {
		t.Fatal("the question is not open")
	}
	r.close()
	l.set(true, engine.Waiting{Session: "s1", Conversation: "n", Named: true, MissingQuestions: true})
	r = newRig(t, dir, Options{Waiting: l.waiting, CloseGrace: time.Millisecond})
	defer r.close()
	r.session("s1", "codex", "/w", 4)
	publishCodex(r, "s1", "n", 0)
	time.Sleep(50 * time.Millisecond)
	publishCodex(r, "s1", "n", 0)
	if open := openIn(read(t, r.st)); len(open) != 1 {
		t.Fatalf("incomplete list closed the question: %v", open)
	}
	l.set(true, engine.Waiting{Session: "s1", Conversation: "n", Named: true})
	publishCodex(r, "s1", "n", 0)
	time.Sleep(50 * time.Millisecond)
	publishCodex(r, "s1", "n", 0)
	if open := openIn(read(t, r.st)); len(open) != 0 {
		t.Fatalf("still open after the agent stopped waiting: %v", open)
	}
}

// A question and the approval that is the same prompt stay one request
// while the engine cannot be read and the approval store still can.
func TestALinkHoldsWhileTheEngineCannotBeRead(t *testing.T) {
	l := &live{}
	q := question("q", "turn")
	l.set(true, engine.Waiting{Session: "s1", Conversation: "n", Named: true, Requests: []engine.WaitingRequest{{ID: "q", Item: q}}, Linked: []string{"a1"}})
	r := newRig(t, t.TempDir(), Options{Waiting: l.waiting, Pending: func(string) ([]wire.Approval, bool) {
		return []wire.Approval{{RequestID: "a1", Title: "Which?", Agent: "codex", Source: wire.SourceAsk, CreatedAt: t0, AllowText: true}}, true
	}})
	defer r.close()
	r.session("s1", "codex", "/w", 4)
	publishCodex(r, "s1", "n", 0, q)
	if len(openIn(read(t, r.st))) != 1 {
		t.Fatal("the question is not open once")
	}
	l.set(false, engine.Waiting{})
	publishCodex(r, "s1", "n", 0)
	if n := len(openIn(read(t, r.st))); n != 1 {
		t.Fatalf("%d requests open for one prompt while the engine cannot be read", n)
	}
}

// After a restart, an approval the last helper left open is closed once
// the approval store says it is gone, even while the engine cannot tell
// about the session and nothing of it was published yet.
func TestAnApprovalGoneIsClosedWhileTheEngineCannotTell(t *testing.T) {
	dir := t.TempDir()
	var gone atomic.Bool
	opts := Options{Pending: func(string) ([]wire.Approval, bool) {
		if gone.Load() {
			return nil, true
		}
		return []wire.Approval{{RequestID: "a", Agent: "codex", Title: "approve?", CreatedAt: t0}}, true
	}, CloseGrace: time.Millisecond}
	r := newRig(t, dir, opts)
	r.session("s1", "codex", "/w", 4)
	info := session.Session{ID: "s1", Agent: "codex", Status: "running", Cwd: "/w", Managed: true}
	r.term.SessionChanged(info)
	r.flush()
	if len(openIn(read(t, r.st))) != 1 {
		t.Fatal("the approval is not open")
	}
	r.close()
	gone.Store(true)
	r = newRig(t, dir, opts)
	defer r.close()
	r.session("s1", "codex", "/w", 4)
	for range 3 {
		r.term.SessionChanged(info)
		r.flush()
		time.Sleep(20 * time.Millisecond)
	}
	if n := len(openIn(read(t, r.st))); n > 0 {
		t.Fatalf("%d approvals still open that the approval store no longer holds", n)
	}
}
