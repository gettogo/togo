package terminal

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/engine"
	"github.com/gettogo/togo/helper/internal/session"
	"github.com/gettogo/togo/helper/internal/wire"
)

const piHeader = "7c1e2a90-3b4d-4c55-9e10-aa11bb22cc33"

func piBatches(t testing.TB, sid string) []engine.Published { return agentCases[0].batches(t, sid) }

// piNew is the recorded session after a /new: the same records under a
// new header id, as Pi writes a new file.
func piNew(t testing.TB, sid, id string) []engine.Published {
	recs := lines(t, adapterData("pisession", "testdata", "session.jsonl"), "session", "")
	for i := range recs {
		recs[i].Data = json.RawMessage(strings.ReplaceAll(string(recs[i].Data), piHeader, id))
	}
	return mapped(t, sid, "pi.session", harness.Env{Cwd: "/Users/user/proj"}, recs)
}

// A /new in the terminal is a new conversation; the old one keeps its
// history and goes offline, since the terminal no longer shows it.
func TestNewConversationInTheSameTerminal(t *testing.T) {
	r := newRig(t, t.TempDir(), Options{})
	defer r.close()
	r.session("s1", "pi", "/Users/user/proj", 10)
	first := piBatches(t, "s1")
	publish(r.term, first)
	second := piNew(t, "s1", "11111111-2222-4333-8444-555555555555")
	for i := range second {
		second[i].Generation = 1
	}
	publish(r.term, second)
	r.flush()
	st := read(t, r.st)
	old := st.conversationOf(t, "s1", piHeader)
	now := st.conversationOf(t, "s1", "11111111-2222-4333-8444-555555555555")
	if old.Availability != "offline" || now.Availability != "online" {
		t.Fatalf("availability old %s, new %s", old.Availability, now.Availability)
	}
	if len(st.messages[old.ID]) == 0 || len(st.messages[old.ID]) != len(st.messages[now.ID]) {
		t.Fatalf("old %d messages, new %d", len(st.messages[old.ID]), len(st.messages[now.ID]))
	}
	b, err := r.term.Bind(context.Background(), old.ID)
	if err != nil || b.Complete || b.Reason != "the terminal shows another conversation" {
		t.Fatalf("binding of the left conversation %+v %v", b, err)
	}
}

// Two agents in one folder are two sessions, each with its own
// conversation, even for the same agent.
func TestTwoSessionsInOneFolder(t *testing.T) {
	r := newRig(t, t.TempDir(), Options{})
	defer r.close()
	r.session("s1", "pi", "/Users/user/proj", 10)
	r.session("s2", "pi", "/Users/user/proj", 11)
	publish(r.term, piBatches(t, "s1"))
	publish(r.term, piNew(t, "s2", "99999999-2222-4333-8444-555555555555"))
	r.flush()
	st := read(t, r.st)
	a := st.conversationOf(t, "s1", piHeader)
	b := st.conversationOf(t, "s2", "99999999-2222-4333-8444-555555555555")
	if a.ID == b.ID || a.ProjectID != b.ProjectID || a.Generation == b.Generation || len(st.convs) != 2 {
		t.Fatalf("conversations %+v %+v", a, b)
	}
}

// A rename keeps the conversation and renames it. An agent that ended
// says so, and the same conversation started again in a new process has
// the same id and a new generation.
func TestRenameEndAndRelaunchKeepTheConversation(t *testing.T) {
	r := newRig(t, t.TempDir(), Options{})
	defer r.close()
	r.session("s1", "pi", "/Users/user/proj", 10)
	publish(r.term, piBatches(t, "s1"))
	r.flush()
	id := ConversationID(host, "s1", piHeader)
	gen := read(t, r.st).convs[id].Generation

	r.term.SessionChanged(session.Session{ID: "s1", Name: "renamed", Agent: "pi", Cwd: "/Users/user/proj", Status: "running", Managed: true})
	r.flush()
	if c := read(t, r.st).convs[id]; c.Title != "renamed" || c.Generation != gen {
		t.Fatalf("after rename %+v", c)
	}
	r.term.SessionChanged(session.Session{ID: "s1", Name: "renamed", Agent: "pi", Cwd: "/Users/user/proj", Status: "ended", Managed: true})
	r.flush()
	if c := read(t, r.st).convs[id]; c.Availability != "ended" {
		t.Fatalf("after the end %+v", c)
	}
	r.session("s1", "pi", "/Users/user/proj", 20) // the relaunched process
	r.term.SessionChanged(session.Session{ID: "s1", Name: "renamed", Agent: "pi", Cwd: "/Users/user/proj", Status: "running", Managed: true})
	publish(r.term, piBatches(t, "s1"))
	r.flush()
	st := read(t, r.st)
	c := st.convs[id]
	if c.Availability != "online" || c.Generation == gen || len(st.convs) != 1 {
		t.Fatalf("after the relaunch %+v (%d conversations)", c, len(st.convs))
	}
}

// A session removed from Togo keeps its conversation, ended.
func TestRemovedSessionKeepsItsConversation(t *testing.T) {
	r := newRig(t, t.TempDir(), Options{})
	defer r.close()
	r.session("s1", "pi", "/Users/user/proj", 10)
	publish(r.term, piBatches(t, "s1"))
	r.flush()
	r.term.SessionRemoved("s1")
	r.flush()
	st := read(t, r.st)
	c := st.conversationOf(t, "s1", piHeader)
	if c.Availability != "ended" || len(st.messages[c.ID]) == 0 {
		t.Fatalf("removed %+v, %d messages", c, len(st.messages[c.ID]))
	}
}

// A file cut or replaced is read again from its start as a new source;
// what the store holds is not written twice.
func TestCutFileIsANewSource(t *testing.T) {
	r := newRig(t, t.TempDir(), Options{Page: 3})
	defer r.close()
	r.session("s1", "pi", "/Users/user/proj", 10)
	all := piBatches(t, "s1")
	publish(r.term, all)
	r.flush()
	id := ConversationID(host, "s1", piHeader)
	before, err := r.term.Bind(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	full := read(t, r.st)
	// The file was cut to its last half and read again from the start.
	cut := all[len(all)/2:]
	for i := range cut {
		cut[i].Restoring = true
	}
	publish(r.term, cut)
	r.flush()
	after, err := r.term.Bind(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	if after.Source == before.Source || after.Read > before.Read {
		t.Fatalf("source %s at %d, then %s at %d", before.Source, before.Read, after.Source, after.Read)
	}
	sameMessages(t, full, read(t, r.st))
}

// A request whose run the agent never reported is still recorded, on a
// run of its own, and the gap is logged: an approval nobody sees is the
// worst outcome.
func TestRequestWithoutItsRunIsStillSeen(t *testing.T) {
	r := newRig(t, t.TempDir(), Options{})
	defer r.close()
	r.session("s1", "crush", "/w/proj", 10)
	q := harness.Item{ID: "q1", Kind: harness.KindQuestion, At: t0, Question: &harness.QuestionBody{Questions: []harness.Question{
		{ID: "0", Prompt: "Which colour?", Options: []harness.Choice{{ID: "red", Label: "Red"}, {ID: "blue", Label: "Blue"}}}}}}
	orphan := q
	orphan.ID, orphan.TurnID = "q2", "turn-never-seen"
	r.term.Published(engine.Published{Session: "s1", Adapter: "crush", Conversation: "c1", Mapped: true, Items: []harness.Item{q, orphan}})
	r.flush()
	st := read(t, r.st)
	if len(st.requests) != 2 {
		t.Fatalf("%d requests open", len(st.requests))
	}
	for _, req := range st.requests {
		if st.runs[req.RunID] == nil || req.State != "open" || len(req.Choices) != 2 {
			t.Fatalf("request %+v, runs %d", req, len(st.runs))
		}
	}
	if !r.logged("came without its turn") {
		t.Fatal("a request without its run was not logged")
	}
}

// An approval reads what the approval store holds; one with nothing to
// choose yet is shown as a note, and it closes as the store closed it.
func TestApprovalsFromTheApprovalStore(t *testing.T) {
	detail := "rm -rf build"
	exp := t0.Add(time.Hour)
	approvals := map[string]wire.Approval{
		"r1": {RequestID: "r1", Title: "Run a command", Subject: &wire.Subject{Kind: wire.SubjectCommand, Text: detail},
			Options: []wire.Option{{N: 1, Label: "Yes"}, {N: 2, Label: "No"}}, ExpiresAt: &exp},
		"r2": {RequestID: "r2", Title: "Sign in"},
	}
	r := newRig(t, t.TempDir(), Options{Approval: func(_, id string) (wire.Approval, bool) {
		a, ok := approvals[id]
		return a, ok
	}})
	defer r.close()
	r.session("s1", "claude", "/w/proj", 10)
	turn := harness.Item{ID: "t1.turn", TurnID: "t1", Kind: harness.KindTurn, At: t0, Turn: &harness.TurnBody{State: harness.StateRunning, Started: t0}}
	ap := func(id, resolved string) harness.Item {
		return harness.Item{ID: "approval-" + id, TurnID: "t1", Kind: harness.KindApproval, At: t0,
			Approval: &harness.ApprovalBody{RequestID: id, Resolved: resolved}}
	}
	pub := func(items ...harness.Item) {
		r.term.Published(engine.Published{Session: "s1", Adapter: "claude", Conversation: "c1", Named: true, Mapped: true, Items: items})
		r.flush()
	}
	pub(turn, ap("r1", ""), ap("r2", ""))
	st := read(t, r.st)
	var req *wireRequest
	for _, q := range st.requests {
		req = q
	}
	if len(st.requests) != 1 || req.Action.Command != detail || len(req.Choices) != 2 || req.ExpiresAt == "" {
		t.Fatalf("requests %+v", st.requests)
	}
	notes := 0
	for _, m := range st.messages[ConversationID(host, "s1", "c1")] {
		if m.Body != nil && strings.Contains(*m.Body, "Sign in") {
			notes++
		}
	}
	if notes != 1 {
		t.Fatalf("%d notes for the approval with nothing to choose", notes)
	}
	delete(approvals, "r1") // the approval store forgets what it closed
	pub(ap("r1", "phone"))
	if st := read(t, r.st); len(st.requests) != 0 {
		t.Fatalf("still open %+v", st.requests)
	}
}
