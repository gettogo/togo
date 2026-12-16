package terminal

import (
	"context"
	"strings"
	"testing"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/engine"
)

// describe stands for the engine's description of each agent's adapter,
// with the capabilities its adapter file declares.
func describe(agent string, untested bool, degraded ...string) func(context.Context, string) (harness.Descriptor, error) {
	caps := map[string][]string{
		"pi":       {harness.CapChat, harness.CapQueue, harness.CapInterrupt},
		"opencode": {harness.CapChat, harness.CapSendAPI, harness.CapQueue, harness.CapInterrupt, harness.CapNeedsApprovals, harness.CapNeedsQuestions},
		"claude":   {harness.CapChat, harness.CapQueue, harness.CapInterrupt, harness.CapNeedsApprovals, harness.CapNeedsQuestions},
		"codex":    {harness.CapChat, harness.CapQueue, harness.CapInterrupt, harness.CapNeedsApprovals, harness.CapNeedsQuestions},
		"crush":    {harness.CapChat, harness.CapQueue, harness.CapInterrupt, harness.CapNeedsQuestions},
		"droid":    {harness.CapChat, harness.CapQueue, harness.CapInterrupt, harness.CapNeedsQuestions},
	}
	return func(context.Context, string) (harness.Descriptor, error) {
		return harness.Descriptor{Adapter: &harness.AdapterInfo{ID: agent, HarnessVersion: "9.9", Untested: untested},
			Capabilities: caps[agent], Degraded: degraded}, nil
	}
}

// What each recorded agent can give a dispatcher: never a complete
// binding today, each for a reason a person can read, and actions only
// where its adapter can do them.
func TestBindingSaysWhatEachAgentGives(t *testing.T) {
	want := map[string]struct {
		identity, reason string
		answer           bool
	}{
		"pi":        {"agent", reasonEnd, false},
		"opencode1": {"agent", reasonEnd, true},
		"opencode2": {"agent", reasonEnd, true},
		"claude":    {"agent", reasonEnd, true},
		"droid":     {"session", "names its session, not the conversation", false},
		"codex":     {"agent", reasonEnd, true},
		"crush":     {"session", "names its session, not the conversation", false},
	}
	for _, tc := range agentCases {
		t.Run(tc.name, func(t *testing.T) {
			r := newRig(t, t.TempDir(), Options{Describe: describe(tc.agent, false)})
			defer r.close()
			r.session("s1", tc.agent, tc.cwd, 5)
			batches := tc.batches(t, "s1")
			publish(r.term, batches)
			r.flush()
			native := batches[len(batches)-1].Conversation
			if want[tc.name].identity == "none" {
				native = ""
			}
			b, err := r.term.Bind(context.Background(), ConversationID(host, "s1", native))
			if err != nil {
				t.Fatal(err)
			}
			w := want[tc.name]
			if b.Complete || b.Identity != w.identity || !strings.Contains(b.Reason, w.reason) {
				t.Fatalf("binding %+v", b)
			}
			if !b.Incarnation.Known() || b.Generation == "" || b.Feed == "" || b.Source == "" || b.Read == 0 || b.Pending != 0 {
				t.Fatalf("binding parts %+v", b)
			}
			// Nothing waits for an answer: none is offered, and an agent
			// that could answer says that is why.
			if a := b.Actions["answer"]; a.Available || a.Reason == "" || (w.answer && w.identity == "agent") != (a.Reason == "nothing waits for an answer") {
				t.Fatalf("answer %+v", a)
			}
		})
	}
}

// Actions follow the adapter's version and the sources it still has; a
// process that cannot be identified gives no binding.
func TestActionsFollowTheAdapter(t *testing.T) {
	for _, tc := range []struct {
		name     string
		describe func(context.Context, string) (harness.Descriptor, error)
		action   string
		why      string
	}{
		{"failing source or refused version", describe("claude", false, harness.CapInterrupt), "stop", "does not serve this now"},
		{"no approvals", describe("pi", false), "answer", "asks nothing"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRig(t, t.TempDir(), Options{Describe: tc.describe})
			defer r.close()
			r.session("s1", "claude", "/w", 5)
			r.term.Published(engine.Published{Session: "s1", Adapter: "claude", Conversation: "c1", Named: true, Mapped: true,
				Items: []harness.Item{{ID: "u1", Kind: harness.KindUser, At: t0, User: &harness.UserBody{Text: "hi", Source: "desk"}}}})
			r.flush()
			b, err := r.term.Bind(context.Background(), ConversationID(host, "s1", "c1"))
			if err != nil {
				t.Fatal(err)
			}
			if a := b.Actions[tc.action]; a.Available || !strings.Contains(a.Reason, tc.why) {
				t.Fatalf("%s: %+v", tc.action, a)
			}
		})
	}
	r := newRig(t, t.TempDir(), Options{Describe: describe("pi", false)})
	defer r.close()
	r.term.Published(engine.Published{Session: "gone", Adapter: "pi", Conversation: "c1", Named: true, Mapped: true,
		Items: []harness.Item{{ID: "u1", Kind: harness.KindUser, At: t0, User: &harness.UserBody{Text: "hi", Source: "desk"}}}})
	r.flush()
	b, err := r.term.Bind(context.Background(), ConversationID(host, "gone", "c1"))
	if err != nil || b.Complete || !strings.Contains(b.Reason, "process") {
		t.Fatalf("unidentified process %+v %v", b, err)
	}
	if _, err := r.term.Bind(context.Background(), "tc-unknown"); err != ErrUnknown {
		t.Fatalf("unknown conversation: %v", err)
	}
}

// An agent newer than its adapter's checked versions, in the same major
// version, is served as version 1 serves it, with a note; one the version
// gate refuses (a new major version: every capability is down) is not.
func TestNewerAgentsAreServed(t *testing.T) {
	for _, tc := range []struct {
		name     string
		describe func(context.Context, string) (harness.Descriptor, error)
		serve    bool
	}{
		{"newer minor", describe("codex", true), true},
		{"new major", describe("codex", false, harness.CapChat, harness.CapQueue, harness.CapInterrupt,
			harness.CapNeedsApprovals, harness.CapNeedsQuestions), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRig(t, t.TempDir(), Options{Describe: tc.describe})
			defer r.close()
			r.session("s1", "codex", "/w", 5)
			r.term.Published(engine.Published{Session: "s1", Adapter: "codex", Conversation: "c1", Named: true, Mapped: true,
				Items: []harness.Item{{ID: "u1", Kind: harness.KindUser, At: t0, User: &harness.UserBody{Text: "hi", Source: "desk"}}}})
			r.flush()
			b, err := r.term.Bind(context.Background(), ConversationID(host, "s1", "c1"))
			if err != nil {
				t.Fatal(err)
			}
			for _, a := range []string{"send", "stop"} {
				if b.Actions[a].Available != tc.serve {
					t.Fatalf("%s: %+v", a, b.Actions[a])
				}
			}
			// Nothing waits for an answer, so none is offered either way.
			if a := b.Actions["answer"]; a.Available || (a.Reason == "nothing waits for an answer") != tc.serve {
				t.Fatalf("answer: %+v", a)
			}
			if (b.Unchecked != "") != tc.serve {
				t.Fatalf("unchecked note %q", b.Unchecked)
			}
		})
	}
}

// Behind the agent is a passing state the binding names as such; a
// lasting reason is not passing.
func TestBehindIsPassing(t *testing.T) {
	r := newRig(t, t.TempDir(), Options{Describe: describe("pi", false)})
	defer r.close()
	r.session("s1", "pi", "/w", 5)
	id := ConversationID(host, "s1", "c1")
	r.term.Published(engine.Published{Session: "s1", Adapter: "pi", Conversation: "c1", Named: true, Mapped: true,
		Items: []harness.Item{{ID: "u1", Kind: harness.KindUser, At: t0, User: &harness.UserBody{Text: "hi", Source: "desk"}}}})
	r.flush()
	b, _ := r.term.Bind(context.Background(), id)
	if b.Passing || b.Reason != reasonEnd {
		t.Fatalf("caught up: passing %v, %q", b.Passing, b.Reason)
	}
	r.term.mu.Lock()
	st := r.term.st
	r.term.st = nil // the store is held: what comes now waits
	r.term.mu.Unlock()
	defer r.term.Attach(st)
	r.term.Published(engine.Published{Session: "s1", Adapter: "pi", Conversation: "c1", Named: true, Mapped: true,
		Items: []harness.Item{{ID: "u2", Kind: harness.KindUser, At: t0, User: &harness.UserBody{Text: "more", Source: "desk"}}}})
	b, _ = r.term.Bind(context.Background(), id)
	if !b.Passing || b.Reason != reasonBehind {
		t.Fatalf("behind: passing %v, %q", b.Passing, b.Reason)
	}
}
