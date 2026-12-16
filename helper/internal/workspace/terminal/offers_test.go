package terminal

import (
	"context"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/engine"
	"github.com/gettogo/togo/helper/internal/session"
)

func TestSilentResumeRefreshesTheProcessBeforeTheNextPoll(t *testing.T) {
	r := newRig(t, t.TempDir(), Options{Tick: time.Hour, Describe: describe("pi", false)})
	defer r.close()
	r.session("s1", "pi", "/w", 5)
	r.term.Published(engine.Published{Session: "s1", Adapter: "pi", Conversation: "c1", Named: true,
		Status: &harness.StatusBlock{Model: "m"}})
	r.flush()
	before := read(t, r.st).convs
	if len(before) != 1 {
		t.Fatal("expected one chat before resume")
	}
	r.session("s1", "pi", "/w", 6)
	r.term.AgentRelaunched("s1")
	r.flush()
	after := read(t, r.st).convs
	for id, c := range before {
		if got, ok := after[id]; !ok || len(after) != 1 || got.Generation == c.Generation ||
			got.Generation != generation("s1", Incarnation{PID: 6, Started: t0.Add(6 * time.Second)}) {
			t.Fatal("resume did not keep the chat and replace its generation")
		}
	}
}

// What the store offers follows everything it depends on, each on its own
// and without a new entry from the agent: the agent naming the
// conversation, a relaunch, and a source that fails and comes back.
func TestTheOfferedActionsFollowTheirCauses(t *testing.T) {
	var mu sync.Mutex
	var degraded []string
	desc := describe("pi", false)
	r := newRig(t, t.TempDir(), Options{Tick: 20 * time.Millisecond, Describe: func(ctx context.Context, id string) (harness.Descriptor, error) {
		d, err := desc(ctx, id)
		mu.Lock()
		d.Degraded = slices.Clone(degraded)
		mu.Unlock()
		return d, err
	}})
	defer func() { r.close() }()
	r.session("s1", "pi", "/w", 5)
	id := ConversationID(host, "s1", "")
	offers := func(step string, want ...string) {
		t.Helper()
		var got []string
		for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
			r.flush()
			c := read(t, r.st).convs[id]
			if c == nil {
				continue
			}
			got = slices.Sorted(slices.Values(c.Actions))
			if slices.Equal(got, want) {
				return
			}
		}
		b, _ := r.term.Bind(context.Background(), id)
		t.Fatalf("%s: the conversation offers %v, want %v; %+v", step, got, want, b)
	}
	// Not named yet: a new conversation in the terminal could not be told
	// apart from it, so nothing is offered.
	r.term.Published(engine.Published{Session: "s1", Adapter: "pi", Mapped: true,
		Items: []harness.Item{{ID: "u1", Kind: harness.KindUser, At: t0, User: &harness.UserBody{Text: "hi", Source: "desk"}}}})
	offers("unnamed")
	// The agent names it in a batch with no new entry, only its status.
	r.term.Published(engine.Published{Session: "s1", Adapter: "pi", Conversation: "c1", Named: true, Mapped: true,
		Status: &harness.StatusBlock{Model: "m"}})
	offers("named", "queue", "send")
	// A relaunch in place is a new agent process: the store offers a new
	// generation nothing until it is declared again.
	r.session("s1", "pi", "/w", 6)
	r.term.SessionChanged(session.Session{ID: "s1", Name: "s1", Agent: "pi", Cwd: "/w", Status: "running", Managed: true})
	offers("relaunched", "queue", "send")
	mu.Lock()
	degraded = []string{harness.CapChat}
	mu.Unlock()
	offers("source failed", "queue")
	mu.Lock()
	degraded = nil
	mu.Unlock()
	offers("source back", "queue", "send")
	if got := read(t, r.st).convs[id].Generation; got != generation("s1", Incarnation{PID: 6, Started: t0.Add(6 * time.Second)}) {
		t.Fatalf("the relaunch did not reach the record: %s", got)
	}
	// A helper that starts again may hear the agent before it names the
	// conversation: once it does, the conversation found again carries
	// its name and offers what that allows.
	r.close()
	r = newRig(t, r.dir, Options{Describe: describe("pi", false)})
	r.session("s1", "pi", "/w", 6)
	r.term.Published(engine.Published{Session: "s1", Adapter: "pi", Mapped: true, Status: &harness.StatusBlock{Model: "m"}})
	r.term.Published(engine.Published{Session: "s1", Adapter: "pi", Conversation: "c1", Named: true, Mapped: true,
		Status: &harness.StatusBlock{Model: "n"}})
	offers("helper restarted", "queue", "send")
	if b, err := r.term.Bind(context.Background(), id); err != nil || b.Native != "c1" || b.Identity != "agent" {
		t.Fatalf("after the restart: %+v, %v", b, err)
	}
}

func TestPiOffersWaitForTheMatchingWriter(t *testing.T) {
	r := newRig(t, t.TempDir(), Options{RequirePiWriter: true, Describe: describe("pi", false), SourceEnd: func(context.Context, string) error { return nil }})
	defer r.close()
	r.session("s1", "pi", "/w", 5)
	r.term.Published(engine.Published{Session: "s1", Adapter: "pi", Conversation: "new", Named: true, Mapped: true, Status: &harness.StatusBlock{Model: "m"}})
	r.flush()
	id := ConversationID(host, "s1", "new")
	b, err := r.term.Bind(t.Context(), id)
	if err != nil || !b.Complete || !b.Actions["send"].Available {
		t.Fatal("writer could not attach", err, b.Reason)
	}
	check := func(want bool) {
		t.Helper()
		for until := time.Now().Add(3 * time.Second); ; time.Sleep(10 * time.Millisecond) {
			r.flush()
			c := read(t, r.st).convs[id]
			if c != nil && slices.Contains(c.Actions, "send") == want && slices.Contains(c.Actions, "queue") == want {
				return
			}
			if time.Now().After(until) {
				t.Fatal("wrong offer while writer ready =", want)
			}
		}
	}
	row := Ready{ConversationID: id, SessionID: "s1", Agent: "pi", Generation: b.Generation}
	stale := row
	stale.Generation = "other"
	defer r.term.Writer(stale, &Writer{})()
	check(false)
	release := r.term.Writer(row, &Writer{})
	check(true)
	release()
	check(false)
}

func TestOpenCodeWriterRequiresTheLiveLaunch(t *testing.T) {
	ready := false
	r := newRig(t, t.TempDir(), Options{
		WorkspaceAction: func(agent, adapter, action string) bool {
			return agent == "opencode" && adapter == "opencode2" && action != "answer"
		},
		Describe: func(ctx context.Context, id string) (harness.Descriptor, error) {
			d, err := describe("opencode", false)(ctx, id)
			d.Adapter.ID = "opencode2"
			return d, err
		},
		OpenCodeLaunchEnd: func(_ context.Context, id string, p engine.PromptProcess) error {
			if id != "s1" || p.PID != 5 || p.Native != "" {
				t.Fatal("wrong process")
			}
			if !ready {
				return context.DeadlineExceeded
			}
			return nil
		},
	})
	defer r.close()
	r.session("s1", "opencode", "/w", 5)
	r.term.Published(engine.Published{Session: "s1", Adapter: "opencode2", Mapped: true, Status: &harness.StatusBlock{Model: "m"}})
	r.flush()
	id := ConversationID(host, "s1", "")
	b, err := r.term.Bind(t.Context(), id)
	if err != nil || b.Identity != "launch" || b.Complete || !b.Passing {
		t.Fatal(err, b.Identity, b.Reason)
	}
	ready = true
	b, err = r.term.Bind(t.Context(), id)
	if err != nil || !b.Complete || !b.Actions["send"].Available {
		t.Fatal(err, b.Identity, b.Reason)
	}
	check := func(want bool) {
		t.Helper()
		for until := time.Now().Add(3 * time.Second); time.Now().Before(until); time.Sleep(10 * time.Millisecond) {
			r.flush()
			c := read(t, r.st).convs[id]
			if c != nil && slices.Contains(c.Actions, "send") == want && slices.Contains(c.Actions, "queue") == want {
				return
			}
		}
		t.Fatal("wrong published open-code writer availability", want)
	}
	row := Ready{SessionID: "s1", Agent: "opencode", ConversationID: id, Generation: b.Generation}
	stale := row
	stale.Generation = "old"
	defer r.term.Writer(stale, &Writer{})()
	check(false)
	release := r.term.Writer(row, &Writer{})
	check(true)
	release()
	check(false)
}
