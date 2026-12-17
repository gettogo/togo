package engine

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/approval"
	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/adapters/codex"
	"github.com/gettogo/togo/helper/internal/harness/spec"
)

// Exercise Waiting with the actual adapter declarations, without starting
// the agents or reaching out to an endpoint.
func formRouteSession(t *testing.T, adapterID string, it harness.Item, hooks Approvals) (*sess, func(string)) {
	t.Helper()
	ad, err := compileAdapter(harness.AdapterFiles()[adapterID], "built-in")
	if err != nil {
		t.Fatal(err)
	}
	e := &Engine{log: &Log{}, cfg: Config{Approvals: hooks}}
	s := &sess{e: e, id: "s_formroute", ctx: t.Context(), ad: ad, gateOK: true, ready: make(chan struct{}),
		env: harness.Env{Endpoint: "127.0.0.1:9123"}}
	close(s.ready)
	e.sessions = map[string]*sess{s.id: s}
	s.needs.open = map[string]harness.QuestionBody{it.ID: *it.Question}
	e.log.Append(s.id, []harness.Item{it})
	return s, func(want string) {
		t.Helper()
		w, ok := e.Waiting(s.id)
		if !ok || len(w.Requests) != 1 || w.Requests[0].ID != it.ID {
			t.Fatal("expected one waiting request")
		}
		if got := w.Requests[0].FormAdapter; got != want {
			t.Fatalf("adapter %s, got route %q, want %q", adapterID, got, want)
		}
	}
}

func TestWaitingFormRequiresTheBoundClaudeHook(t *testing.T) {
	hooks := approval.New(approval.Config{})
	it := twoQuestions()
	s, check := formRouteSession(t, "claude", it, hooks)
	check("")
	prompts := []string{it.Question.Questions[0].Prompt, it.Question.Questions[1].Prompt}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	done := make(chan bool, 1)
	go func() {
		_, ok := hooks.WaitQuestionFor(ctx, s.id, prompts, it.ID)
		done <- ok
	}()
	for !hooks.QuestionWaiting(s.id) {
		select {
		case <-ctx.Done():
			t.Fatal("hook did not begin waiting")
		case <-time.After(time.Millisecond):
		}
	}
	check("claude")
	changed := twoQuestions()
	changed.Question.Questions[1].Prompt = "Another question?"
	s.e.log.Append(s.id, []harness.Item{changed})
	check("")
	s.e.log.Append(s.id, []harness.Item{it})
	check("claude")
	if _, taken, _ := hooks.AnswerQuestionFor(s.id, it.ID, prompts, []string{"Blue", "Pear"}, true); !taken || !<-done {
		t.Fatal("availability checks consumed the hook")
	}
	check("")
}

func TestWaitingFormRequiresAnAvailableServerRoute(t *testing.T) {
	for _, tc := range []struct{ adapter, target, want string }{
		{"opencode", "que_1", "opencode"},
		{"opencode", "per_1", ""},
		{"opencode2", "frm_1~ses_1", "opencode2"},
		{"opencode2", "frm_1~global", "opencode2"},
		{"opencode2", "frm_1", ""},
		{"opencode2", "per_1~ses_1", ""},
		{"codex", "rq-7", ""}, // the log alone cannot establish a live request
	} {
		t.Run(tc.adapter+"/"+tc.target, func(t *testing.T) {
			it := question(tc.target, asked, false)
			it.Question.Questions[0].Options = nil // a single text field is a form
			s, check := formRouteSession(t, tc.adapter, it, nil)
			check(tc.want)
			if tc.want == "" {
				return
			}
			s.env.Endpoint = ""
			check("")
			s.env.Endpoint = "127.0.0.1:9123"
			s.gateOK = false
			check("")
			s.gateOK = true
			it.Question.Answerable = boolPtr(false)
			s.e.log.Append(s.id, []harness.Item{it})
			check("")
			it.Question.Answerable = nil
			s.e.log.Append(s.id, []harness.Item{it})
			check(tc.want)
			s.ad.Actions[harness.ActionAnswer] = spec.Action{Routes: spec.Routes{Builtin: "screen_answer"}}
			check("")
		})
	}
}

func TestAnExplicitlyUnanswerableQuestionNeverRunsTheAction(t *testing.T) {
	r := newMemoryRig(t, "call", "s_formsdisabled")
	it := question(r.target, asked, false)
	it.Question.Answerable = boolPtr(false)
	r.publish(it)
	if res := r.answer(t); res.Result != harness.ResultFallback || r.sent() != 0 {
		t.Fatalf("result %s, sent %d", res.Result, r.sent())
	}
}

func TestCodexPrintIncludesThePrivateRunnerOccurrence(t *testing.T) {
	app := codex.NewAppServer(harness.Env{SessionID: "s_formprint"})
	record := harness.Record{At: asked, Data: json.RawMessage(`{"id":7,"method":"item/tool/requestUserInput","params":{"questions":[{"id":"q","question":"Where?"}]}}`)}
	var previous string
	for _, marker := range []string{"occurrence-a", "occurrence-b"} {
		record.RequestOccurrence = marker
		items, _ := app.Map(record)
		if len(items) != 1 || items[0].Question == nil || items[0].Question.Occurrence != marker {
			t.Fatal("the mapper did not keep the runner's marker")
		}
		if print := printOf(items[0]); print == previous {
			t.Fatal("reusing a request number gave the same question print")
		} else {
			previous = print
		}
	}
}
