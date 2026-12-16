package terminal

import (
	"context"
	"sync/atomic"
	"testing"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/engine"
)

func TestBindingChecksTheCurrentSourceEnd(t *testing.T) {
	for _, agent := range []string{"pi", "codex", "claude", "crush", "opencode", "opencode2", "droid"} {
		t.Run(agent, func(t *testing.T) {
			calls := 0
			r := newRig(t, t.TempDir(), Options{Describe: describe(agent, false), SourceEnd: func(_ context.Context, id string) error {
				if id != "s1" {
					t.Fatal(id)
				}
				calls++
				if calls == 1 {
					return context.DeadlineExceeded
				}
				return nil
			}})
			defer r.close()
			r.session("s1", agent, "/w", 5)
			r.term.Published(engine.Published{Session: "s1", Adapter: agent, Conversation: "c1", Named: true, Mapped: true,
				Items: []harness.Item{{ID: "u1", Kind: harness.KindUser, At: t0, User: &harness.UserBody{Text: "hi", Source: "desk"}}}})
			r.flush()
			bind := func() Binding {
				b, err := r.term.Bind(t.Context(), ConversationID(host, "s1", "c1"))
				if err != nil {
					t.Fatal(err)
				}
				return b
			}
			b := bind()
			if agent == "droid" {
				if b.Complete || b.Passing || b.Reason != reasonEnd || calls != 0 {
					t.Fatal(b.Reason, calls)
				}
				return
			}
			if b.Complete || !b.Passing || b.Reason != reasonSampling {
				t.Fatal(b.Reason, calls)
			}
			if b = bind(); !b.Complete || b.Passing || b.Reason != "" || calls != 2 {
				t.Fatal(b.Reason, calls)
			}
		})
	}
}

func TestFirstPiBindingRequiresTheLiveLaunchMark(t *testing.T) {
	const path = "/test/session.jsonl"
	var gone atomic.Bool
	ready := false
	r := newRig(t, t.TempDir(), Options{Describe: describe("pi", false), PiLaunchFile: func(id string) string {
		if gone.Load() {
			return ""
		}
		return path
	}, PiLaunchEnd: func(_ context.Context, id string, p engine.PiProcess) error {
		if id != "s1" || p.PID != 5 || p.LaunchFile != path || p.Native != "" {
			t.Fatal("wrong process or candidate")
		}
		if !ready {
			return context.DeadlineExceeded
		}
		return nil
	}})
	defer r.close()
	r.session("s1", "pi", "/w", 5)
	r.term.Published(engine.Published{Session: "s1", Adapter: "pi", Mapped: true, Status: &harness.StatusBlock{Model: "m"}})
	r.flush()
	bind := func() Binding {
		b, err := r.term.Bind(t.Context(), ConversationID(host, "s1", ""))
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	if b := bind(); b.Complete || !b.Passing {
		t.Fatal("unmarked", b.Reason)
	}
	ready = true
	if b := bind(); !b.Complete || !b.Actions["send"].Available || !b.Actions["queue"].Available || b.Actions["answer"].Available || b.Actions["stop"].Available {
		t.Fatal("first prompt", b.Reason, b.Actions)
	}
	gone.Store(true)
	if b := bind(); b.Complete || b.Actions["send"].Available {
		t.Fatal("missing path", b.Reason)
	}
}
