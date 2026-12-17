package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/gettogo/togo/helper/internal/session"
	"slices"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/adapters/codex"
	"github.com/gettogo/togo/helper/internal/harness/source"
	"github.com/gettogo/togo/helper/internal/harness/spec"
)

// The item log survives endpoint changes and coalesces duplicate ids.
// Count what the Codex mapper in each session actually receives.
type countedCodexHooks struct {
	*codex.Hooks
	calls []string
}

func (h *countedCodexHooks) Map(r harness.Record) ([]harness.Item, []harness.Op) {
	var p struct {
		Session string `json:"session_id"`
		Event   string `json:"hook_event_name"`
		ID      string `json:"tool_use_id"`
	}
	_ = json.Unmarshal(r.Data, &p)
	h.calls = append(h.calls, p.Session+"/"+p.Event+p.ID)
	return h.Hooks.Map(r)
}

func init() {
	harness.RegisterMapper("test.codexHooks", func(env harness.Env) harness.Mapper {
		return &countedCodexHooks{Hooks: codex.NewHooks(env)}
	})
}

// The app server answers initialize but has no loaded thread yet. A hook
// sent by the respawned process can precede the return from RelaunchWith.
func TestCodexHooksAcrossEndpointReplacement(t *testing.T) {
	for _, tc := range []struct {
		name  string
		burst int
		fail  bool
	}{{"first prompt", 0, false}, {"queued calls", 100, false}, {"failed respawn", 0, true}} {
		t.Run(tc.name, func(t *testing.T) {
			const id = "s_codexhook2"
			e := fakeServerEngine(t, "serve")
			t.Cleanup(func() { e.Forget(id) })
			a := e.adapters["codex"]
			a.Harness = spec.Gate{}
			a.Endpoint.Server = e.adapters["fakesrv"].Endpoint.Server
			f := a.Feeds["hooks"]
			f.Mapper = "test.codexHooks"
			a.Feeds["hooks"] = f
			e.cfg.Scale = 0.05
			e.cfg.Status = func(string) string { return "idle" }
			e.cfg.Sessions = fakeSessions{id: {ID: id, Agent: "codex", Cwd: e.cfg.TogoHome, Managed: true}}
			launch := func() {
				if args := e.EndpointArgs("codex", id, e.cfg.TogoHome); len(args) != 2 {
					t.Fatal("no Codex app server")
				}
			}
			send := func(thread, event, tool string) string {
				data, _ := json.Marshal(map[string]string{"session_id": thread, "hook_event_name": event,
					"turn_id": thread + "-turn", "prompt": "first prompt", "tool_use_id": tool, "tool_name": "Read"})
				source.Hooks.Deliver(id, source.Payload{Kind: source.BusHook, Event: event, Data: data})
				return thread + "/" + event + tool
			}
			calls := func(s *sess) []string {
				s.mu.Lock()
				defer s.mu.Unlock()
				return slices.Clone(s.mappers[f.Mapper].(*countedCodexHooks).calls)
			}
			var old *sess
			var want []string
			e.cfg.Relaunch = func(_ context.Context, _ string, _ int, _ []string, mark session.Mark) error {
				undo := mark()
				launch()
				if !old.restartPending.Load() {
					t.Fatal("endpoint replacement was not pending")
				}
				if tc.fail {
					want = append(want, send("old", "UserPromptSubmit", ""))
					undo()
					return errors.New("respawn failed")
				}
				if tc.burst > 0 {
					old.mu.Lock() // hold the old mapper while the burst arrives
					defer old.mu.Unlock()
				}
				want = append(want, send("new", "SessionStart", ""), send("new", "UserPromptSubmit", ""))
				for i := range tc.burst {
					want = append(want, send("new", "PreToolUse", fmt.Sprint(i)))
				}
				if tc.burst == 0 && source.Hooks.Drain(id, 200*time.Millisecond) {
					t.Error("new hooks drained into the old session")
				}
				return nil
			}
			launch()
			var err error
			old, err = e.served(t.Context(), id)
			if err != nil {
				t.Fatal(err)
			}
			waitFor(t, func() bool { return source.Hooks.Subscribed(id) })
			prior := send("old", "SessionStart", "")
			if !source.Hooks.Drain(id, 5*time.Second) {
				t.Fatal("old hook did not drain")
			}
			r := &spec.Relaunch{Argv: []string{"codex", "resume", "new"}}
			res, err := e.runRelaunch(t.Context(), old, r, nil)
			if tc.fail {
				if err != nil || res.Result != harness.ResultFailed {
					t.Fatalf("failed respawn: %+v %v", res, err)
				}
				want = append(want, send("old", "Stop", ""))
				if !source.Hooks.Drain(id, 5*time.Second) || !slices.Equal(calls(old), append([]string{prior}, want...)) {
					t.Fatal("old reader did not recover in order after failed respawn")
				}
				return
			}
			if err != nil || res.Result != harness.ResultRelaunched {
				t.Fatalf("relaunch: %+v %v", res, err)
			}
			// A hook must wake the new session even when no phone is connected.
			if !source.Hooks.Drain(id, 5*time.Second) {
				t.Fatal("new hooks did not drain")
			}
			next, err := e.served(t.Context(), id)
			if err != nil || next == old {
				t.Fatalf("no replacement: %v", err)
			}
			if got := calls(old); !slices.Equal(got, []string{prior}) {
				t.Errorf("old reader received %d calls, want just the old SessionStart", len(got))
			}
			if got := calls(next); !slices.Equal(got, want) {
				t.Errorf("new reader received %d calls, want %d in order", len(got), len(want))
			}
		})
	}
}
