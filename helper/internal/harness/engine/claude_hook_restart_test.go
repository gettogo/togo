package engine

import (
	"context"
	"encoding/json"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/approval"
	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/panelock"
)

// The waiting hook gets the answer, but the helper never learns the outcome.
type interruptedClaudeHook struct{ *approval.Store }

func (h interruptedClaudeHook) AnswerQuestionFor(session, target string, prompts, choices []string, workspace bool) (bool, bool, bool) {
	waiting, taken, other := h.Store.AnswerQuestionFor(session, target, prompts, choices, workspace)
	if waiting {
		runtime.Goexit()
	}
	return waiting, taken, other
}

func TestInterruptedClaudeHookBlocksBothAnswerPaths(t *testing.T) {
	const id, target = "s_hookrestart", "toolu_A"
	for _, from := range []string{"phone", "workspace"} {
		t.Run(from, func(t *testing.T) {
			cfg := approval.Config{Tmux: quietTmux{}, Pub: quietPub{}, Path: filepath.Join(t.TempDir(), "approvals.json")}
			start := func(ap Approvals) *memoryRig {
				e, s := questionEngine(t, id, ap)
				claudeAnswering(s, "claude_ask")
				r := &memoryRig{e: e, s: s, id: id, target: target}
				r.publish(question(target, asked, false))
				return r
			}
			wait := func(ap *approval.Store) <-chan []string {
				return hookFor(t, ap, id, func(ctx context.Context) ([]string, bool) {
					return ap.WaitQuestionFor(ctx, id, []string{"Overwrite?"}, target)
				})
			}
			read := func(r *memoryRig) Question {
				t.Helper()
				ctx, unlock, err := panelock.AcquireAnswers(t.Context(), id)
				if err != nil {
					t.Fatal(err)
				}
				defer unlock()
				q, ok := r.e.QuestionAt(ctx, id, target)
				if !ok || !q.Open || q.Answered || q.Print == "" {
					t.Fatal("expected an open question")
				}
				return q
			}

			ap := approval.New(cfg)
			first := start(interruptedClaudeHook{ap})
			got := wait(ap)
			ctx := t.Context()
			if from == "workspace" {
				ctx = WithQuestion(WithoutKeys(ctx), read(first).Print)
			}
			done := make(chan struct{})
			go func() {
				defer close(done)
				res, err := first.e.Act(ctx, harness.ActionRequest{Session: id, Action: harness.ActionAnswer, Target: target,
					Args: map[string]json.RawMessage{"answers": json.RawMessage(`{"a":["y"]}`)}})
				t.Errorf("the interrupted call returned %+v, %v", res, err)
			}()
			select {
			case <-done:
			case <-time.After(10 * time.Second):
				t.Fatal("the hook handoff stalled")
			}
			if t.Failed() {
				return
			}
			if a := <-got; len(a) != 1 || a[0] != "Yes" {
				t.Fatalf("the hook received %v", a)
			}
			first.e.Unload(id)

			// No clean shutdown or Flush before reading the mark.
			restored := approval.New(cfg)
			defer restored.Flush()
			second := start(restored)
			retry := wait(restored)
			q := read(second)
			if !q.InDoubt {
				t.Fatal("workspace lost the pending hook answer")
			}
			for _, call := range []context.Context{t.Context(), WithQuestion(WithoutKeys(t.Context()), q.Print)} {
				if res := answerAFrom(t, call, second.e, id); res.Reason != harness.ReasonDoubt || !restored.QuestionWaiting(id) {
					t.Fatalf("retry after restart: %+v", res)
				}
			}
			second.publish(question(target, asked, true))
			if restored.QuestionInDoubt(id, questionIdentity(question(target, asked, false))) {
				t.Fatal("the transcript result did not settle the original answer")
			}
			second.publish(question(target, asked.Add(time.Second), false))
			applied(t, answerA(t, second.e, id))
			if a := <-retry; len(a) != 1 || a[0] != "Yes" {
				t.Fatalf("the fresh ask received %v", a)
			}
		})
	}
}
