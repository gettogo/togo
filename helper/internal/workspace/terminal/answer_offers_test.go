package terminal

import (
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/engine"
	"github.com/gettogo/togo/helper/internal/wire"
	"github.com/gettogo/togo/helper/internal/wire/workspace"
	"github.com/gettogo/togo/helper/internal/workspace/store"
)

// Answer is offered only while a request waits that can be answered from
// here; otherwise the reason is the request's own, or that nothing waits.
func TestAnswerIsOfferedOnlyForAnAnswerableRequest(t *testing.T) {
	d := harness.Descriptor{Adapter: &harness.AdapterInfo{ID: "codex"}, Capabilities: []string{harness.CapNeedsApprovals}}
	base := Binding{Agent: "codex", Availability: "online", Identity: "agent", Unanswerable: map[string]string{}}
	if a := actions(d, base)["answer"]; a.Available || a.Reason != "nothing waits for an answer" {
		t.Fatalf("with nothing open: %+v", a)
	}
	only := base
	only.OpenRequests = []string{"q1"}
	only.Unanswerable = map[string]string{"q1": "it asks several questions at once; answer it in the terminal"}
	if a := actions(d, only)["answer"]; a.Available || a.Reason != only.Unanswerable["q1"] {
		t.Fatalf("with a terminal-only request: %+v", a)
	}
	both := only
	both.OpenRequests = []string{"q1", "q2"}
	if a := actions(d, both)["answer"]; !a.Available {
		t.Fatalf("with an answerable request: %+v", a)
	}
}

// An agent whose records do not name the conversation takes an answer in
// its dialog all the same, and nothing else; with no session known, or for
// an agent answered another way, nothing.
func TestAnAnswerInADialogNeedsNoNamedConversation(t *testing.T) {
	for _, tc := range []struct {
		agent, identity string
		want            bool
	}{{"copilot", "session", true}, {"copilot", "none", false}, {"codex", "session", false}, {"copilot", "agent", true}} {
		d := harness.Descriptor{Adapter: &harness.AdapterInfo{ID: tc.agent}, Capabilities: []string{harness.CapChat, harness.CapNeedsApprovals}}
		b := Binding{Agent: tc.agent, Availability: "online", Identity: tc.identity, OpenRequests: []string{"q"}, Unanswerable: map[string]string{}}
		a := actions(d, b)
		if a["answer"].Available != tc.want || a["send"].Available != (tc.identity == "agent") {
			t.Errorf("%s, %s: %+v", tc.agent, tc.identity, a)
		}
		b.Availability = "offline"
		if actions(d, b)["answer"].Available {
			t.Errorf("%s offline takes an answer", tc.agent)
		}
	}
}

// A request only the terminal can answer says so in its response mode.
func TestATerminalOnlyRequestSaysSo(t *testing.T) {
	multi := harness.Item{ID: "q", TurnID: "t", Kind: harness.KindQuestion, At: time.Unix(1, 0), Question: &harness.QuestionBody{
		Questions: []harness.Question{{ID: "0", Prompt: "Pick", Multi: true, Options: []harness.Choice{{ID: "a", Label: "A"}, {ID: "b", Label: "B"}}}}}}
	r, ok := questionRequest(multi, "")
	if !ok || r.updates[0].ResponseMode != "terminal" || r.unanswerable == "" {
		t.Fatalf("several choices: %+v", r)
	}
	one := multi
	one.Question = &harness.QuestionBody{Questions: []harness.Question{{ID: "0", Prompt: "Pick", Options: []harness.Choice{{ID: "a", Label: "A"}}}}}
	if r, _ := questionRequest(one, ""); r.updates[0].ResponseMode != "live" || r.unanswerable != "" {
		t.Fatalf("one choice: %+v", r)
	}
	unknown := harness.Item{ID: "approval-r1", TurnID: "t", Kind: harness.KindApproval, At: time.Unix(1, 0), Approval: &harness.ApprovalBody{RequestID: "r1"}}
	if r, _ := approvalRequest(unknown, wire.Approval{}, false, &store.RequestUpdate{RunNative: "t", Native: "r1", State: "open", ResponseMode: "live"}, ""); r.updates[0].ResponseMode != "terminal" {
		t.Fatalf("no known choices: %+v", r)
	}
}

// An approval whose dialog cannot be answered from here is the terminal's
// in the record too; an ask a hook waits on is live.
func TestOnlyAnAskIsAnsweredFromHere(t *testing.T) {
	it := harness.Item{ID: "approval-r1", TurnID: "t", Kind: harness.KindApproval, At: time.Unix(1, 0), Approval: &harness.ApprovalBody{RequestID: "r1"}}
	options := []wire.Option{{N: 1, Label: "Yes", Role: wire.RoleApprove}, {N: 2, Label: "No", Role: wire.RoleDeny}}
	typed, _ := approvalRequest(it, wire.Approval{RequestID: "r1", Title: "Run?", Source: wire.SourceScreen, Options: options}, true, nil, "")
	asked, _ := approvalRequest(it, wire.Approval{RequestID: "r1", Title: "Run?", Source: wire.SourceAsk, Options: options}, true, nil, "")
	if typed.unanswerable == "" || typed.updates[0].ResponseMode != terminalOnly {
		t.Fatalf("typed: %+v", typed)
	}
	if asked.unanswerable != "" || asked.updates[0].ResponseMode != "live" {
		t.Fatalf("ask: %+v", asked)
	}
}

// Each request is published as the dispatcher would take it, whatever else
// waits in the conversation: live only when its answer is not refused.
func TestARequestThatWouldBeRefusedIsNeverLive(t *testing.T) {
	options := []wire.Option{{N: 1, Label: "Yes", Role: wire.RoleApprove}, {N: 2, Label: "No", Role: wire.RoleDeny}}
	approval := func(id, source string) engine.WaitingRequest {
		return engine.WaitingRequest{ID: id, Approval: &wire.Approval{RequestID: id, Title: "Run?", Source: source, Options: options},
			Item: harness.Item{ID: "approval-" + id, Kind: harness.KindApproval, At: time.Unix(1, 0), Approval: &harness.ApprovalBody{RequestID: id}}}
	}
	question := engine.WaitingRequest{ID: "q", Item: harness.Item{ID: "q", Kind: harness.KindQuestion, At: time.Unix(1, 0),
		Question: &harness.QuestionBody{Questions: []harness.Question{{ID: "0", Prompt: "Pick", Options: []harness.Choice{{ID: "a", Label: "A"}}}}}}}
	c := newConv("c", "s", "n", "f")
	c.agent = "codex"
	s := &sessionState{id: "s"}
	term := &Terminal{opt: Options{Logf: t.Logf}, convs: map[string]*conv{"c": c}, sessions: map[string]*sessionState{"s": s}}
	check := func(want map[string]bool) {
		t.Helper()
		b := term.bindingOf(c)
		if len(b.OpenRequests) != len(want) {
			t.Fatalf("open %v", b.OpenRequests)
		}
		for id, live := range want {
			u := c.reqs[id].updates[0]
			if (u.ResponseMode == "live") != live || (b.Unanswerable[id] == "") != live || u.Unanswerable != b.Unanswerable[id] {
				t.Errorf("%s: %s, %q; the dispatcher says %q", id, u.ResponseMode, u.Unanswerable, b.Unanswerable[id])
			}
		}
	}
	keep := func() {
		for _, q := range []engine.WaitingRequest{approval("screen", wire.SourceScreen), approval("ask", wire.SourceAsk), question} {
			term.keepOpen(c, s, q)
		}
	}
	keep()
	check(map[string]bool{"screen": false, "ask": true, "q": true})
	// What the agent waits on cannot be read: its questions are not
	// answered meanwhile, though the ask still is.
	s.unknown = true
	term.holdQuestions(s)
	check(map[string]bool{"screen": false, "ask": true, "q": false})
	s.unknown = false
	keep()
	check(map[string]bool{"screen": false, "ask": true, "q": true})
}

type endedApprovals struct{ decision, choice string }

func (endedApprovals) lookup(string, string) (wire.Approval, bool) { return wire.Approval{}, false }
func (e endedApprovals) ended(string) (string, string)             { return e.decision, e.choice }

// An approval answered from the phone closes with what the approval store
// kept of that answer; one closed at the desk with nothing.
func TestAnApprovalAnsweredHereClosesWithItsChoice(t *testing.T) {
	for _, c := range []struct{ resolved, decision, choice string }{{"phone", "allowed", "1"}, {"desk", "", ""}} {
		cv := newConv("c", "s", "n", "f")
		open := store.RequestUpdate{RunNative: "t", Native: "r1", Question: "Run?", ResponseMode: "live", State: "open",
			Choices: []workspace.Choice{{ID: "1", Label: "Yes"}, {ID: "2", Label: "No"}}}
		cv.reqs["r1"] = &reqEntry{open: open}
		it := harness.Item{ID: "approval-r1", TurnID: "t", Kind: harness.KindApproval, At: time.Unix(1, 0),
			Approval: &harness.ApprovalBody{RequestID: "r1", Resolved: c.resolved}}
		cv.apply(engine.Published{Items: []harness.Item{it}}, endedApprovals{"allowed", "1"}, 100, func(string, ...any) {})
		u := cv.reqs["r1"].updates
		last := u[len(u)-1]
		if last.State != "answered" || last.Decision != c.decision || last.ChoiceID != c.choice {
			t.Fatalf("%s: closed %+v", c.resolved, last)
		}
	}
}
