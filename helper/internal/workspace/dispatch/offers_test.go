package dispatch

import (
	"context"
	"slices"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gettogo/togo/helper/internal/agents"
	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/engine"
	"github.com/gettogo/togo/helper/internal/session"
	"github.com/gettogo/togo/helper/internal/wire/workspace"
	"github.com/gettogo/togo/helper/internal/workspace/store"
	"github.com/gettogo/togo/helper/internal/workspace/terminal"
)

// Give every agent all four capabilities. The snapshot must still limit
// the actions to those the workspace actually serves. Exercise each one
// through Command, with a real engine for the agents that accept input.
func TestWorkspaceOffersOnlyServedActions(t *testing.T) {
	for _, adapter := range []string{"pi", "opencode2", "claude"} {
		t.Run(adapter, func(t *testing.T) {
			var r *rig
			if adapter == "pi" {
				r = newRig(t, false, nil)
			} else if adapter == "claude" {
				r = claudeRig(t, false)
			} else {
				r = openCodeRig(t, new(cut))
			}
			r.lane.Handback()
			b := r.bind.b
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			var pending atomic.Pointer[engine.Waiting]
			pending.Store(&engine.Waiting{Session: b.SessionID, Conversation: b.Native, Named: true})
			term := offerTerminal(b, adapter, &pending)
			term.Attach(r.db)
			defer term.Close()
			svc := Start(ctx, r.db, r.Engine, TerminalBinder{QueueTokens: r.bind, Terminal: term}, term)
			defer svc.Close()
			publish := func(id, native string, active bool) string {
				p := engine.Published{Session: id, Adapter: id, Conversation: native, Named: true, Mapped: true, Status: &harness.StatusBlock{Model: "stub"}}
				if id == b.SessionID {
					p.Adapter = adapter
				}
				if active {
					now := time.Now()
					p.Items = []harness.Item{
						{ID: "turn", TurnID: "turn", Kind: harness.KindTurn, At: now, Turn: &harness.TurnBody{State: harness.StateRunning, Started: now}},
						{ID: "q", TurnID: "turn", Kind: harness.KindQuestion, At: now, Question: &harness.QuestionBody{Questions: []harness.Question{{ID: "0", Prompt: "Which?", AllowText: true}}}},
					}
				}
				// Text-only replies need a waiting hook or server in
				// addition to the question in the transcript.
				if active && id == b.SessionID && answerServed(b.Agent, adapter) {
					pending.Store(&engine.Waiting{Session: id, Conversation: native, Named: true, Requests: []engine.WaitingRequest{
						{ID: "q", Item: p.Items[1], FormAdapter: adapter},
					}})
				}
				term.Published(p)
				return terminal.ConversationID(r.db.HostID(), id, native)
			}
			id := publish(b.SessionID, b.Native, false)
			waitForLane(t, svc, id)
			for _, active := range []bool{false, true} {
				unsupported := map[string]string{}
				if adapter == "pi" {
					for _, a := range agents.Registry {
						if a.ID != "pi" && a.ID != "claude" {
							// The registry calls OpenCode 1 "opencode".
							unsupported[publish(a.ID, a.ID, active)] = a.ID
						}
					}
				}
				if active {
					publish(b.SessionID, b.Native, true)
				}
				seen := map[string]bool{}
				var chat *workspace.Conversation
				var run *workspace.Run
				for ctx.Err() == nil {
					if err := term.Flush(ctx); err != nil {
						t.Fatal(err)
					}
					page, err := r.db.Snapshot(ctx, store.SnapshotRequest{})
					if err != nil {
						t.Fatal(err)
					}
					for _, it := range page.Items {
						switch x := it.(type) {
						case *workspace.Conversation:
							if agent, ok := unsupported[x.ID]; ok {
								// Codex and OpenCode 1 answer through their own
								// server, while a question waits.
								answers := active && answerServed(agent, agent) && slices.Equal(x.Actions, []string{"answer"})
								if len(x.Actions) > 0 && !answers {
									t.Fatalf("%s offered %v", agent, x.Actions)
								}
								seen[x.ID] = true
							}
							if x.ID == id {
								chat = x
							}
						case *workspace.Run:
							if x.ConversationID == id {
								run = x
							}
						}
					}
					if chat != nil && slices.Contains(chat.Actions, "queue") && (!active || run != nil) {
						break
					}
					time.Sleep(10 * time.Millisecond)
				}
				if chat == nil || ctx.Err() != nil {
					t.Fatal("missing conversation or actions")
				}
				checkCommands(t, ctx, r, svc, chat, run, active)
				if len(seen) != len(unsupported) || len(term.Online()) != 1 {
					t.Fatalf("checked %d of %d unsupported agents, writer roster %d", len(seen), len(unsupported), len(term.Online()))
				}
			}
		})
	}
}

func offerTerminal(b Binding, adapter string, pending *atomic.Pointer[engine.Waiting]) *terminal.Terminal {
	return terminal.New(terminal.Options{
		WorkspaceAction: Serves,
		Waiting: func(id string) (engine.Waiting, bool) {
			if w := pending.Load(); w != nil && w.Session == id {
				return *w, true
			}
			return engine.Waiting{}, false
		},
		Describe: func(_ context.Context, id string) (harness.Descriptor, error) {
			name := id
			if id == b.SessionID {
				name = adapter
			}
			return harness.Descriptor{Adapter: &harness.AdapterInfo{ID: name}, Capabilities: []string{harness.CapChat, harness.CapQueue, harness.CapInterrupt, harness.CapNeedsQuestions}}, nil
		},
		Resolve: func(_ context.Context, id string) (session.Session, error) {
			agent := id
			if id == b.SessionID {
				agent = b.Agent
			}
			return session.Session{ID: id, Name: id, Agent: agent, Cwd: "/w", Status: "running", Managed: true}, nil
		},
		Incarnation: func(context.Context, string) (terminal.Incarnation, error) { return b.Incarnation, nil },
		SourceEnd:   func(context.Context, string) error { return nil },
	})
}

func checkCommands(t *testing.T, ctx context.Context, r *rig, svc *Service, chat *workspace.Conversation, run *workspace.Run, active bool) {
	t.Helper()
	id := chat.ID
	want := []string{"queue", "send"}
	if active {
		want = []string{"queue", "stop"}
		if answerServed(chat.Agent, chat.Agent) {
			// The question waiting is answered from here.
			want = []string{"queue", "answer", "stop"}
		}
	}
	if !slices.Equal(chat.Actions, want) {
		t.Fatalf("offered %v want %v", chat.Actions, want)
	}
	// Send before queue, so a queued prompt cannot block the immediate one.
	for _, action := range []string{"send", "queue", "stop"} {
		if !slices.Contains(chat.Actions, action) {
			continue
		}
		cmd := action
		var in store.Intent
		if action == "stop" {
			in = store.Stop{ConversationID: id, Generation: chat.Generation, RunID: run.ID, RunRev: run.Rev}
		} else {
			mode := "now"
			if action == "queue" {
				mode = "queue"
			}
			if active {
				cmd += "-active"
			}
			in = store.Send{ConversationID: id, Generation: chat.Generation, Mode: mode, Content: &store.Content{Text: cmd}}
		}
		rec, err := svc.Command(ctx, "owner", cmd, in)
		if err != nil || rec.State != "accepted" {
			t.Fatalf("offered %s: %s %s %v", cmd, rec.State, rec.Reason, err)
		}
		if !active {
			r.waitStatus(t, cmd, "applied")
		}
	}
}

func TestAttachBacksOffUntilRosterChanges(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := new(testRoster)
		b := Binding{Binding: terminal.Binding{ConversationID: "chat", SessionID: "s", Agent: "pi", Generation: "g"}}
		f.set(b)
		var calls atomic.Int32
		probe := &binding{check: func() { calls.Add(1) }}
		svc := Start(t.Context(), new(store.Store), new(engine.Engine), probe, f)
		defer svc.Close()
		check := func(want int) {
			t.Helper()
			synctest.Wait()
			if calls := int(calls.Load()); calls != want {
				t.Fatalf("got %d probes, want %d", calls, want)
			}
		}
		check(1)
		for i, gap := range []time.Duration{1, 2, 4, 8, 8} {
			time.Sleep(gap*time.Second - time.Millisecond)
			check(i + 1)
			time.Sleep(time.Millisecond)
			check(i + 2)
		}
		time.Sleep(time.Second)
		f.set(b)
		check(7)
		time.Sleep(time.Second)
		check(8)
	})
}

func TestWriterRosterFollowsOpenCodeAdapter(t *testing.T) {
	var v2 atomic.Bool
	r := openCodeRig(t, new(cut))
	r.lane.Handback()
	b := r.bind.b
	term := terminal.New(terminal.Options{
		Tick:            30 * time.Millisecond,
		WorkspaceAction: Serves,
		Describe: func(context.Context, string) (harness.Descriptor, error) {
			adapter := "opencode"
			if v2.Load() {
				adapter = "opencode2"
			}
			return harness.Descriptor{Adapter: &harness.AdapterInfo{ID: adapter}, Capabilities: []string{harness.CapChat, harness.CapQueue, harness.CapInterrupt}}, nil
		},
		Resolve: func(context.Context, string) (session.Session, error) {
			return session.Session{ID: b.SessionID, Agent: b.Agent, Cwd: "/w", Status: "running", Managed: true}, nil
		},
		Incarnation: func(context.Context, string) (terminal.Incarnation, error) { return b.Incarnation, nil },
		SourceEnd:   func(context.Context, string) error { return nil },
	})
	term.Attach(r.db)
	defer term.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	term.Published(engine.Published{Session: b.SessionID, Adapter: b.Agent, Conversation: b.Native, Named: true, Mapped: true, Status: &harness.StatusBlock{Model: "stub"}})
	if err := term.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	id := terminal.ConversationID(r.db.HostID(), b.SessionID, b.Native)
	cap, err := term.Bind(ctx, id)
	if err != nil || !cap.Actions["send"].Available || len(term.Online()) != 0 {
		t.Fatal("OpenCode 1 should have chat capability but no writer", err)
	}
	for _, enabled := range []bool{true, false} {
		change := term.Changed()
		v2.Store(enabled)
		select {
		case <-change:
		case <-ctx.Done():
			t.Fatal("no adapter change")
		}
		if (len(term.Online()) == 1) != enabled {
			t.Fatal("wrong roster for adapter", enabled)
		}
	}
}

func TestEditorChecksFollowViewersAndQueuedWork(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := &Service{ctx: t.Context()}
		var watch editorWatch
		check := func(want bool) {
			t.Helper()
			synctest.Wait()
			if watch.needed(false, s.viewers.Load(), false) != want {
				t.Fatal("wrong sampling state with", s.viewers.Load(), "viewers")
			}
		}
		first, second := make(chan struct{}), make(chan struct{})
		check(false)
		s.WorkspaceOpened(first)
		s.WorkspaceOpened(second)
		close(first)
		check(true)
		now := time.Now()
		for range 12 {
			watch.sampled(now, "", false)
		}
		if watch.next.Sub(now) != 30*time.Second {
			t.Fatal("idle polling did not back off")
		}
		if watch.needed(true, 1, true) || !watch.next.IsZero() {
			t.Fatal("an active turn should pause editor checks and reset the wait")
		}
		watch.sampled(now, unsentText, true)
		if watch.next.Sub(now) != 600*time.Millisecond {
			t.Fatal("draft should be checked again soon")
		}
		close(second)
		check(false)
		if !watch.next.IsZero() || !watch.needed(false, 0, true) {
			t.Fatal("a queued prompt must wake the writer without a viewer")
		}
	})
}
