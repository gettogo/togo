package terminal

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/engine"
	"github.com/gettogo/togo/helper/internal/session"
	"github.com/gettogo/togo/helper/internal/wire"
	"github.com/gettogo/togo/helper/internal/wire/workspace"
	"github.com/gettogo/togo/helper/internal/workspace/store"
)

// live stands for what the engine says a session waits on, for the cases
// that are about this package's own rule.
type live struct {
	mu   sync.Mutex
	ok   bool
	w    engine.Waiting
	read int
}

func (l *live) set(ok bool, w engine.Waiting) {
	l.mu.Lock()
	l.ok, l.w = ok, w
	l.mu.Unlock()
}

func (l *live) waiting(string) (engine.Waiting, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.read++
	return l.w, l.ok
}

func question(id, turn string) harness.Item {
	return harness.Item{ID: id, TurnID: turn, Kind: harness.KindQuestion, At: t0, Question: &harness.QuestionBody{
		Questions: []harness.Question{{ID: "0", Prompt: "Which?", AllowText: true}}}}
}

func openIn(st state) []string {
	var out []string
	for _, q := range st.requests {
		if q.State == "open" {
			out = append(out, q.ID)
		}
	}
	return out
}

// A relaunch in place (the pane respawned, no end announced) is a new
// process: the binding and the conversation take its pid and generation.
func TestRelaunchInPlaceIsANewProcess(t *testing.T) {
	l := &live{ok: true}
	r := newRig(t, t.TempDir(), Options{Waiting: l.waiting})
	defer r.close()
	r.session("s1", "codex", "/p", 10)
	r.term.Published(engine.Published{Session: "s1", Adapter: "codex", Conversation: "c", Named: true, Mapped: true,
		Items: []harness.Item{{ID: "u1", Kind: harness.KindUser, At: t0, User: &harness.UserBody{Text: "hi", Source: "desk"}}}})
	r.flush()
	id := ConversationID(host, "s1", "c")
	gen := read(t, r.st).convs[id].Generation
	r.session("s1", "codex", "/p", 20)
	r.term.SessionChanged(session.Session{ID: "s1", Name: "s1", Agent: "codex", Cwd: "/p", Status: "running", Managed: true})
	r.flush()
	b, err := r.term.Bind(context.Background(), id)
	if err != nil || b.Incarnation.PID != 20 || b.Generation == gen || read(t, r.st).convs[id].Generation != b.Generation {
		t.Fatalf("after a relaunch in place: %+v %v", b, err)
	}
}

// When a turn ends with its question open, the binding and the store
// agree on what is open; a question still waited on stays open, on a run
// of its own.
func TestTurnEndKeepsBindingAndStoreTogether(t *testing.T) {
	l := &live{ok: true}
	r := newRig(t, t.TempDir(), Options{Waiting: l.waiting})
	defer r.close()
	r.session("s1", "codex", "/p", 10)
	q := question("q1", "t1")
	running := harness.Item{ID: "t1", TurnID: "t1", Kind: harness.KindTurn, At: t0, Turn: &harness.TurnBody{State: harness.StateRunning, Started: t0}}
	l.set(true, engine.Waiting{Session: "s1", Conversation: "c", Named: true, Requests: []engine.WaitingRequest{{ID: "q1", Item: q}}})
	pub := func(items ...harness.Item) {
		r.term.Published(engine.Published{Session: "s1", Adapter: "codex", Conversation: "c", Named: true, Mapped: true, Items: items})
		r.flush()
	}
	pub(running, q)
	ended := running
	ended.Turn = &harness.TurnBody{State: harness.StateOK, Started: t0, Ended: &t0}
	for _, still := range []bool{true, false} {
		if !still {
			l.set(true, engine.Waiting{Session: "s1", Conversation: "c", Named: true})
		}
		pub(ended)
		time.Sleep(time.Second + 100*time.Millisecond)
		r.flush()
		b, _ := r.term.Bind(context.Background(), ConversationID(host, "s1", "c"))
		open := openIn(read(t, r.st))
		if len(open) != len(b.OpenRequests) || (len(open) == 1) != still {
			t.Fatalf("still waited on %v: store has %d open, binding %v", still, len(open), b.OpenRequests)
		}
	}
}

// A removed session takes nothing more: a late batch does not bring its
// conversation back.
func TestRemovedIsFinal(t *testing.T) {
	r := newRig(t, t.TempDir(), Options{})
	defer r.close()
	r.session("s1", "pi", "/Users/user/proj", 10)
	publish(r.term, piBatches(t, "s1"))
	r.flush()
	r.term.SessionRemoved("s1", 0)
	r.flush()
	publish(r.term, piBatches(t, "s1"))
	r.term.SessionChanged(session.Session{ID: "s1", Name: "s1", Agent: "pi", Status: "running", Managed: true})
	r.flush()
	if c := read(t, r.st).conversationOf(t, "s1", piHeader); c.Availability != "ended" {
		t.Fatalf("a removed session came back %s", c.Availability)
	}
}

// A conversation the agent has not named yet is in the record at once,
// with its question; when the agent names it, it keeps its id and the
// question its id; a helper that starts again finds it by its name.
func TestConversationNamedLater(t *testing.T) {
	dir := t.TempDir()
	l := &live{ok: true}
	r := newRig(t, dir, Options{Waiting: l.waiting})
	r.session("s1", "codex", "/p", 10)
	q := question("q1", "t1")
	l.set(true, engine.Waiting{Session: "s1", Requests: []engine.WaitingRequest{{ID: "q1", Item: q}}})
	r.term.Published(engine.Published{Session: "s1", Adapter: "codex", Mapped: true, Items: []harness.Item{q}})
	r.flush()
	before := read(t, r.st)
	unnamed := ConversationID(host, "s1", "")
	open := openIn(before)
	if before.convs[unnamed] == nil || len(open) != 1 {
		t.Fatalf("before the name: %d conversations, %d open", len(before.convs), len(open))
	}
	l.set(true, engine.Waiting{Session: "s1", Conversation: "c", Named: true, Requests: []engine.WaitingRequest{{ID: "q1", Item: q}}})
	r.term.Published(engine.Published{Session: "s1", Adapter: "codex", Conversation: "c", Named: true, Mapped: true, Items: []harness.Item{q}})
	r.flush()
	after := read(t, r.st)
	if len(after.convs) != 1 || after.convs[unnamed] == nil || fmt.Sprint(openIn(after)) != fmt.Sprint(open) {
		t.Fatalf("after the name: %d conversations, open %v, was %v", len(after.convs), openIn(after), open)
	}
	r.close()

	again := newRig(t, dir, Options{Waiting: l.waiting})
	defer again.close()
	again.session("s1", "codex", "/p", 10)
	again.term.Published(engine.Published{Session: "s1", Adapter: "codex", Conversation: "c", Named: true, Mapped: true, Restoring: true, Items: []harness.Item{q}})
	again.flush()
	if st := read(t, again.st); len(st.convs) != 1 || st.convs[unnamed] == nil || fmt.Sprint(openIn(st)) != fmt.Sprint(open) {
		t.Fatalf("after a restart: %d conversations, open %v", len(st.convs), openIn(st))
	}
}

// An empty new session is in the record at once, before anything is
// published, so a person can open it and type the first prompt.
func TestEmptySessionIsRecordedAtOnce(t *testing.T) {
	l := &live{ok: true}
	l.set(true, engine.Waiting{Session: "s1"})
	r := newRig(t, t.TempDir(), Options{Waiting: l.waiting})
	defer r.close()
	r.session("s1", "pi", "/p", 10)
	r.term.SessionChanged(session.Session{ID: "s1", Name: "s1", Agent: "pi", Cwd: "/p", Status: "running", Managed: true})
	r.flush()
	if st := read(t, r.st); len(st.convs) != 1 || st.convs[ConversationID(host, "s1", "")] == nil {
		t.Fatalf("%d conversations for an empty session", len(st.convs))
	}
}

// A failed read of what the session waits on closes nothing; the binding
// says its requests cannot be answered for now.
func TestUnknownIsNotNone(t *testing.T) {
	l := &live{ok: true}
	r := newRig(t, t.TempDir(), Options{Waiting: l.waiting})
	defer r.close()
	r.session("s1", "codex", "/p", 10)
	q := question("q1", "t1")
	l.set(true, engine.Waiting{Session: "s1", Conversation: "c", Named: true, Requests: []engine.WaitingRequest{{ID: "q1", Item: q}}})
	r.term.Published(engine.Published{Session: "s1", Adapter: "codex", Conversation: "c", Named: true, Mapped: true, Items: []harness.Item{q}})
	r.flush()
	l.set(false, engine.Waiting{})
	r.term.SessionChanged(session.Session{ID: "s1", Name: "s1", Agent: "codex", Cwd: "/p", Status: "running", Managed: true})
	time.Sleep(time.Second + 100*time.Millisecond)
	r.flush()
	b, _ := r.term.Bind(context.Background(), ConversationID(host, "s1", "c"))
	if len(openIn(read(t, r.st))) != 1 || !b.Unsure || b.Actions["answer"].Available || !strings.Contains(b.Unanswerable["q1"], "cannot be read") {
		t.Fatalf("after a failed read: binding %+v", b)
	}
}

// What is kept is a copy: the engine changing its items or status
// afterwards changes nothing in the record.
func TestKeptBatchesAreCopies(t *testing.T) {
	r := newRig(t, t.TempDir(), Options{})
	defer r.close()
	r.session("s1", "pi", "/p", 10)
	pct := 40.0
	st := &harness.StatusBlock{Model: "m1", ContextPercent: &pct, Meters: []harness.Meter{{ID: "5h", Label: "5h", Percent: 10}}}
	it := harness.Item{ID: "a1", Kind: harness.KindAssistant, At: t0, Assistant: &harness.TextBody{Text: "before"}}
	items := []harness.Item{it}
	r.term.Published(engine.Published{Session: "s1", Adapter: "pi", Conversation: "c", Named: true, Mapped: true, Items: items, Status: st})
	items[0].Assistant.Text, st.Model, *st.ContextPercent, st.Meters[0].Percent = "after", "m2", 99, 99
	r.flush()
	got := read(t, r.st)
	c := got.conversationOf(t, "s1", "c")
	m := got.messages[c.ID][0]
	if m.Item.Assistant.Text != "before" || c.Status.Model != "m1" || *c.Status.ContextPercent != 40 || c.Status.Meters[0].Percent != 10 {
		t.Fatalf("kept %q, status %+v", m.Item.Assistant.Text, c.Status)
	}
}

// A request that outlived its turn and was moved to a run of its own
// stays one open request when its item is published again under the old
// turn: no row is left open behind it.
func TestMovedRequestLeavesNoOpenRowBehind(t *testing.T) {
	l := &live{ok: true}
	r := newRig(t, t.TempDir(), Options{Waiting: l.waiting, CloseGrace: 20 * time.Millisecond})
	defer r.close()
	r.session("s1", "codex", "/p", 10)
	q := question("q1", "t1")
	running := harness.Item{ID: "t1", TurnID: "t1", Kind: harness.KindTurn, At: t0, Turn: &harness.TurnBody{State: harness.StateRunning, Started: t0}}
	ended := running
	ended.Turn = &harness.TurnBody{State: harness.StateOK, Started: t0, Ended: &t0}
	l.set(true, engine.Waiting{Session: "s1", Conversation: "c", Named: true, Requests: []engine.WaitingRequest{{ID: "q1", Item: q}}})
	pub := func(items ...harness.Item) {
		r.term.Published(engine.Published{Session: "s1", Adapter: "codex", Conversation: "c", Named: true, Mapped: true, Items: items})
		r.flush()
	}
	pub(running, q)
	pub(ended)
	pub(q)
	pub(q)
	time.Sleep(50 * time.Millisecond)
	r.flush()
	if open := openIn(read(t, r.st)); len(open) != 1 {
		t.Fatalf("%d requests open for one question", len(open))
	}
}

// An approval first known from the approval store alone, then from the
// engine with its turn, is one open request: the row it had before it
// was known on its turn does not stay open behind it.
func TestApprovalFoundOnItsTurnLater(t *testing.T) {
	l := &live{ok: true}
	a := wire.Approval{RequestID: "r1", Title: "Allow it", Options: []wire.Option{{N: 1, Label: "Yes"}}}
	var mu sync.Mutex
	pending := []wire.Approval{a}
	r := newRig(t, t.TempDir(), Options{Waiting: l.waiting, CloseGrace: 20 * time.Millisecond,
		Pending: func(string) ([]wire.Approval, bool) {
			mu.Lock()
			defer mu.Unlock()
			return pending, true
		}})
	defer r.close()
	r.session("s1", "claude", "/p", 10)
	l.set(true, engine.Waiting{Session: "s1", Conversation: "c", Named: true})
	r.term.Published(engine.Published{Session: "s1", Adapter: "claude", Conversation: "c", Named: true, Mapped: true,
		Items: []harness.Item{{ID: "t1", TurnID: "t1", Kind: harness.KindTurn, At: t0, Turn: &harness.TurnBody{State: harness.StateRunning, Started: t0}}}})
	r.flush()
	item := harness.Item{ID: "approval-r1", TurnID: "t1", Kind: harness.KindApproval, At: t0, Approval: &harness.ApprovalBody{RequestID: "r1"}}
	l.set(true, engine.Waiting{Session: "s1", Conversation: "c", Named: true, Requests: []engine.WaitingRequest{{ID: "r1", Item: item, Approval: &a}}})
	r.term.SessionChanged(session.Session{ID: "s1", Name: "s1", Agent: "claude", Cwd: "/p", Status: "running", Managed: true})
	time.Sleep(50 * time.Millisecond)
	r.flush()
	if open := openIn(read(t, r.st)); len(open) != 1 {
		t.Fatalf("%d requests open for one approval", len(open))
	}
}

// A reread of the agent's past that shows a running turn as over for a
// moment, while its question is still waited on, neither ends the
// question nor records it a second time.
func TestRereadDoesNotEndAWaitedOnRun(t *testing.T) {
	l := &live{ok: true}
	r := newRig(t, t.TempDir(), Options{Waiting: l.waiting, CloseGrace: 20 * time.Millisecond})
	defer r.close()
	r.session("s1", "codex", "/p", 10)
	q := question("q1", "t1")
	running := harness.Item{ID: "t1", TurnID: "t1", Kind: harness.KindTurn, At: t0, Turn: &harness.TurnBody{State: harness.StateRunning, Started: t0}}
	over := running
	over.Turn = &harness.TurnBody{State: harness.StateOK, Started: t0, Ended: &t0}
	l.set(true, engine.Waiting{Session: "s1", Conversation: "c", Named: true, Requests: []engine.WaitingRequest{{ID: "q1", Item: q}}})
	pub := func(restoring bool, items ...harness.Item) {
		r.term.Published(engine.Published{Session: "s1", Adapter: "codex", Conversation: "c", Named: true, Mapped: true, Restoring: restoring, Items: items})
		r.flush()
	}
	pub(false, running, q)
	pub(true, over, q)
	pub(false, running)
	time.Sleep(50 * time.Millisecond)
	r.flush()
	ev, err := r.st.Follow(context.Background(), store.FollowRequest{After: r.st.Epoch() + ".0"})
	if err != nil {
		t.Fatal(err)
	}
	var reqs []string
	for _, it := range decode(t, ev.Put) {
		if q, ok := it.(*workspace.Request); ok {
			reqs = append(reqs, q.State)
		}
	}
	if len(reqs) != 1 || reqs[0] != "open" {
		t.Fatalf("requests %v, want one open", reqs)
	}
}

// A question kept on a run made up for it, still open when the helper
// stops and gone when the next one looks, ends with that run: nothing is
// left running that the agent never heard of.
func TestAMadeUpRunEndsWithItsQuestionAfterARestart(t *testing.T) {
	dir := t.TempDir()
	l := &live{ok: true}
	opt := Options{Waiting: l.waiting, CloseGrace: 20 * time.Millisecond, Sessions: func(context.Context) ([]string, error) { return []string{"s1"}, nil }}
	l.set(true, engine.Waiting{Session: "s1", Conversation: "c", Named: true, Requests: []engine.WaitingRequest{{ID: "q1", Item: question("q1", "t1")}}})
	done := engine.Published{Session: "s1", Adapter: "opencode", Conversation: "c", Named: true, Mapped: true, History: engine.HistoryComplete}
	start := func() *rig {
		r := newRig(t, dir, opt)
		r.session("s1", "opencode", "/p", 10)
		r.term.Published(done)
		r.term.SessionChanged(session.Session{ID: "s1", Name: "s1", Agent: "opencode", Cwd: "/p", Status: "running", Managed: true})
		r.flush()
		return r
	}
	active := func(r *rig) string {
		for _, c := range read(t, r.st).convs {
			return c.ActiveRunID
		}
		return ""
	}
	r := start()
	if len(openIn(read(t, r.st))) != 1 || active(r) == "" {
		t.Fatal("the question is not open on a run")
	}
	r.close()
	l.set(true, engine.Waiting{Session: "s1", Conversation: "c", Named: true})
	r = start()
	defer func() { r.close() }()
	for deadline := time.Now().Add(5 * time.Second); len(openIn(read(t, r.st))) != 0 || active(r) != ""; time.Sleep(20 * time.Millisecond) {
		if r.flush(); time.Now().After(deadline) {
			t.Fatalf("%d questions open, active run %q", len(openIn(read(t, r.st))), active(r))
		}
	}
}
