package dispatch

import (
	"crypto/rand"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness/e2e/support"
	"github.com/gettogo/togo/helper/internal/harness/enginetest"
	"github.com/gettogo/togo/helper/internal/harness/procs"
	"github.com/gettogo/togo/helper/internal/harness/sessiongen"
	"github.com/gettogo/togo/helper/internal/workspace/store"
	"github.com/gettogo/togo/helper/internal/workspace/terminal"
)

func claudeRig(t *testing.T, first bool) *rig {
	t.Helper()
	env := support.NewEnv(t, 10*time.Minute)
	pids := support.ProcsOf(t)
	log, err := sessiongen.Write(env.Home, new(sessiongen.Claude), sessiongen.Script{Seed: 43, Start: env.Start, Cwd: env.Cwd, Turns: []sessiongen.Turn{{Prompt: "Step 1: desk", Say: 12}}})
	if err != nil {
		t.Fatal(err)
	}
	path := log.Main()
	native := strings.TrimSuffix(filepath.Base(path), ".jsonl")
	if first {
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
	r := env.RigWith(t, enginetest.Options{Agent: "claude", PanePIDs: pids, NoRedact: true})
	hook, _ := json.Marshal(map[string]string{"hook_event_name": "SessionStart", "session_id": native, "transcript_path": path, "source": "startup", "cwd": env.Cwd})
	r.Deliver("SessionStart", hook)
	r.Term.Show(r.Term.MustCapture("harness/engine/testdata/input/claude-suggested-prompt.ansi"))
	if first {
		r.Settle(time.Second)
	} else {
		support.SettleUntil(r, 1)
	}
	b := Binding{Binding: terminal.Binding{ConversationID: "chat", SessionID: r.ID, Native: native, Generation: "g", Agent: "claude", Availability: "online", Complete: true, Actions: map[string]terminal.Action{"send": {Available: true}, "queue": {Available: true}}}}
	b.Incarnation.PID = pids()[0]
	b.Incarnation.Started, err = procs.Started(b.Incarnation.PID)
	if err != nil {
		t.Fatal(err)
	}
	r.Term.OnSubmit = func(text string) {
		f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY|os.O_CREATE, 0600)
		if err != nil {
			t.Error(err)
			return
		}
		defer f.Close()
		for _, row := range []map[string]any{
			{"type": "user", "message": map[string]string{"role": "user", "content": text}, "promptSource": "typed"},
			{"type": "system", "subtype": "turn_duration", "durationMs": 55},
		} {
			row["sessionId"] = native
			row["uuid"] = rand.Text()
			row["timestamp"] = time.Now().UTC()
			if err := json.NewEncoder(f).Encode(row); err != nil {
				t.Error(err)
			}
		}
	}
	return attachRig(t, r, b, log, nil)
}

func TestClaudeProof(t *testing.T) {
	for _, tc := range []string{"first", "resumed", "hook only", "conflict", "queue", "draft", "dialog"} {
		t.Run(tc, func(t *testing.T) {
			ctx := t.Context()
			r := claudeRig(t, tc == "first")
			mode := "now"
			save := r.Term.OnSubmit
			switch tc {
			case "hook only", "conflict":
				r.Term.OnSubmit = func(text string) {
					hook, _ := json.Marshal(map[string]string{"hook_event_name": "UserPromptSubmit", "session_id": r.bind.b.Native, "transcript_path": r.log.Main(), "prompt": text, "prompt_id": "different"})
					r.Deliver("UserPromptSubmit", hook)
					if tc == "conflict" {
						save("different")
					}
				}
			case "draft":
				r.Term.Show(r.Term.MustCapture("harness/engine/testdata/input/claude-typed-over-suggestion.ansi"))
			case "dialog":
				r.Term.Show(r.Term.MustCapture("harness/adapters/claude/testdata/screens/ask-step1.ansi"))
			case "queue":
				mode = "queue"
				r.bind.b.ActiveRun = "hold"
			}
			rec, _, err := r.lane.Submit(ctx, "person", "one", mode, "Step 1: desk")
			switch tc {
			case "dialog", "draft":
				if len(r.Term.Log()) != 0 || rec.State == "applied" {
					t.Fatal("typed into occupied terminal")
				}
				return
			case "queue":
				if err != nil || len(r.Term.Log()) != 0 {
					t.Fatal(err, rec.State)
				}
				r.bind.b.ActiveRun = ""
				if err := r.lane.Step(ctx); err != nil {
					t.Fatal(err)
				}
			case "hook only":
				if err != nil || rec.Reason != store.AwaitingAgent {
					t.Fatal(rec.State, rec.Reason, err)
				}
				r.Read()
				if !r.DrainHooks(5 * time.Second) {
					t.Fatal("hook not read")
				}
				_ = r.lane.Step(ctx)
				r.waitStatus(t, "one", "accepted")
				save("Step 1: desk")
			case "conflict":
				r.waitStatus(t, "one", "uncertain")
				save("Step 1: desk")
			default:
				if err != nil {
					t.Fatal(rec.State, rec.Reason, err)
				}
			}
			r.waitStatus(t, "one", "applied")
			if !slices.Equal(r.Term.Submitted(), []string{"Step 1: desk"}) {
				t.Fatal("not exactly one prompt")
			}
		})
	}
}

func TestClaudeTerminalCommands(t *testing.T) {
	for _, text := range []string{"/help", "!echo hello"} {
		t.Run(text[:1], func(t *testing.T) {
			r := claudeRig(t, false)
			r.Term.OnSubmit = nil
			_, _, err := r.lane.Submit(t.Context(), "person", "terminal", "now", text)
			if err != nil {
				t.Fatal(err)
			}
			r.waitStatus(t, "terminal", "settled")
			rec, err := r.db.ReadReceipt(t.Context(), "terminal")
			if err != nil || rec.State != "settled" || rec.Reason != "sent_only" || rec.MessageID == "" || rec.RequestID != "" || !slices.Equal(r.Term.Submitted(), []string{text}) {
				t.Fatal(rec.State, rec.Reason, err)
			}
		})
	}
}

func TestClaudeStopBoundToChat(t *testing.T) {
	r := claudeRig(t, false)
	ctx := t.Context()
	p := r.bind.b.process()
	stop := r.Engine.PromptInterrupt(ctx, r.ID, "claude", p)
	if stop == nil {
		t.Fatal("cannot stop current session")
	}
	p.Native = "another"
	if r.Engine.PromptInterrupt(ctx, r.ID, "claude", p) != nil {
		t.Fatal("stop crossed conversations")
	}
	if sent, err := stop.InterruptRun(ctx, func() bool { return false }); sent || err == nil || len(r.Term.Log()) != 0 {
		t.Fatal("stale run received keys")
	}
	hook, _ := json.Marshal(map[string]string{"hook_event_name": "SessionStart", "session_id": p.Native, "transcript_path": filepath.Join(filepath.Dir(r.log.Main()), p.Native+".jsonl"), "source": "clear"})
	r.Deliver("SessionStart", hook)
	r.Read()
	if !r.DrainHooks(5 * time.Second) {
		t.Fatal("clear hook not read")
	}
	if sent, err := stop.InterruptRun(ctx, func() bool { return true }); sent || err == nil || len(r.Term.Log()) != 0 {
		t.Fatal("stop crossed clear")
	}
	if r.lane.target.Ready(ctx, r.bind.b.process()) {
		t.Fatal("writer crossed clear")
	}
}
