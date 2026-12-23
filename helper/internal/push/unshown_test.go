package push

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/adapters/hookstyle"
	"github.com/gettogo/togo/helper/internal/harness/e2e/support"
	"github.com/gettogo/togo/helper/internal/harness/enginetest"
	"github.com/gettogo/togo/helper/internal/wire"
)

// Recorded plan reviews and a file change, from the agent's record, hook
// and screen through the engine and the approval store to the phone, its
// notifications, the Watch and the Live Activity: none is given a way to
// approve, and an approval that comes all the same types nothing.
func TestWhatIsNotShownIsNotApprovedFromAway(t *testing.T) {
	for _, c := range []struct {
		name, agent, screen string
		record              func(t *testing.T, e support.Env)
		hooks               func(t *testing.T, e support.Env, r *enginetest.Rig)
	}{
		{"its hook", "copilot", "real-plan-review", nil, copilotPlanHooks},
		{"its screen", "copilot", "real-plan-review", nil, nil},
		{"its record", "kimi", "real-plan-review", kimiPlan, nil},
		{"its screen", "kimi", "real-plan-review", nil, nil},
		{"its screen", "cursor", "real-plan-ready", nil, nil},
		{"its screen", "droid", "real-spec-approval-80x24", nil, nil},
		{"its screen", "cline", "real-permission-edit", nil, nil},
	} {
		t.Run(c.agent+"/"+c.name, func(t *testing.T) {
			e := support.NewEnv(t, 10*time.Minute)
			if c.record != nil {
				c.record(t, e)
			}
			r := e.Rig(t, c.agent)
			if c.hooks != nil {
				c.hooks(t, e, r)
			}
			var items []harness.Item
			if c.record != nil || c.hooks != nil {
				st := r.SettleUntil(support.Quick, func(st enginetest.State) bool {
					items = support.Items(st, func(it harness.Item) bool {
						return it.Kind == harness.KindQuestion && len(it.Question.Answered) == 0
					})
					return len(items) == 1
				})
				if len(items) != 1 {
					t.Fatalf("%d open questions in %d items", len(items), len(st.Items))
				}
				// The engine's own offer, before the dialog is read.
				for _, a := range r.WaitPending(1, support.Quick) {
					if err := r.Answer(a.RequestID, "approve"); err == nil {
						t.Fatal("the offer was approved")
					}
				}
			}
			r.Term.Open(&enginetest.Dialog{Screen: r.Term.MustCapture("detect/testdata/" + c.agent + "/" + c.screen + ".txt")})
			r.Look()
			var open []wire.Approval
			for _, a := range r.WaitPending(1, support.Quick) {
				if a.Source != wire.SourceAsk {
					open = append(open, a)
				}
			}
			if len(open) != 1 {
				t.Fatalf("%d dialogs open", len(open))
			}
			raw, err := r.Call(wire.MethodApprovalList, map[string]any{})
			if err != nil || strings.Contains(string(raw), `"approve"`) || !strings.Contains(string(raw), `"deny"`) {
				t.Fatalf("%v: listed as %s", err, raw)
			}
			pushed := newEnv(t, 0)
			pushed.pairWith(t, "dev_a", func(p *wire.PairParams) { p.LiveActivityStartToken = startToken })
			pushed.pairWith(t, "w_watch", func(p *wire.PairParams) { p.Platform = wire.PlatformWatch })
			for _, ev := range r.Events() {
				if o, ok := ev.Payload.(wire.ApprovalOpenEvent); ok {
					pushed.handle(wire.Event{Kind: ev.Kind, SessionID: o.Approval.SessionID, Payload: o})
				}
			}
			sent := 0
			for _, p := range pushed.relay.received() {
				if p.Kind == relayLiveActivity {
					continue
				}
				sent++
				m := pushed.open(t, p.Ciphertext, pushed.opener(t, p.Ciphertext))
				if m.AllowText || m.Title != wire.InspectionWarning {
					t.Errorf("pushed %+v", m)
				}
				for _, o := range m.Options {
					if o.Role != wire.RoleDeny {
						t.Errorf("pushed with %+v", o)
					}
				}
			}
			if sent == 0 {
				t.Fatal("nothing was pushed")
			}
			live, _ := pushed.livePushes()
			for _, p := range live {
				if ctx := pushed.liveCtx(t, p, "dev_a"); ctx.Answer != "" && ctx.Answer != liveAnswerDeny {
					t.Errorf("the Live Activity answers %q", ctx.Answer)
				}
			}
			answers := []string{"approve"}
			for _, o := range open[0].Options {
				if o.Role != wire.RoleDeny {
					answers = append(answers, fmt.Sprintf("option:%d", o.N))
				}
			}
			for _, d := range answers {
				if err := r.Answer(open[0].RequestID, d); err == nil {
					t.Errorf("%s was taken", d)
				}
			}
			for _, it := range items {
				for _, o := range it.Question.Questions[0].Options {
					if o.ID == it.Question.Deny {
						continue
					}
					res, err := r.Act("answer", it.ID, map[string]any{"answers": map[string][]string{it.Question.Questions[0].ID: {o.ID}}})
					if err == nil && res.Result != harness.ResultFallback {
						t.Errorf("the chat's %q: %+v", o.ID, res)
					}
				}
			}
			if keys := r.Term.KeysSent(); len(keys) != 0 {
				t.Fatalf("keys %q", keys)
			}
		})
	}
}

// copilotPlanHooks are the recorded hooks up to the plan.
func copilotPlanHooks(t *testing.T, e support.Env, r *enginetest.Rig) {
	b, err := os.ReadFile("../harness/adapters/copilot/testdata/hooks-ask.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	d, _ := hookstyle.For("copilot")
	last := map[string]json.RawMessage{}
	for _, line := range bytes.Split(b, []byte("\n")) {
		var ev struct {
			Event   string          `json:"event"`
			Payload json.RawMessage `json:"payload"`
		}
		if json.Unmarshal(line, &ev) != nil {
			continue
		}
		last[ev.Event] = ev.Payload
		if ev.Event == "preToolUse" && bytes.Contains(line, []byte("exit_plan_mode")) {
			break
		}
	}
	for _, n := range []string{"sessionStart", "userPromptSubmitted", "preToolUse"} {
		f, err := hookstyle.Reduce(d, n, bytes.ReplaceAll(last[n], []byte("/Users/jamie/proj"), []byte(e.Cwd)), nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := r.Hook(f); err != nil {
			t.Fatal(err)
		}
		r.WaitHooksIdle(support.Quick)
	}
}

// kimiPlan is the recorded wire log up to the plan it asks about.
func kimiPlan(t *testing.T, e support.Env) {
	b, err := os.ReadFile("../harness/adapters/kimi/testdata/wire-prompts.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.SplitAfter(string(b), "\n")[:83]
	sum := sha256.Sum256([]byte(e.Cwd))
	dir := filepath.Join(e.Home, ".kimi-code/sessions/wd_proj_"+hex.EncodeToString(sum[:])[:12], "session_55f1d276-50b5-406f-87af-e14c92b9bcca/agents/main")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "wire.jsonl"), []byte(strings.ReplaceAll(strings.Join(lines, ""), "/w/proj", e.Cwd)), 0o600); err != nil {
		t.Fatal(err)
	}
}
