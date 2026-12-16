package engine

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/approval"
	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/panelock"
	"github.com/gettogo/togo/helper/internal/session"
)

func init() {
	harness.RegisterAdapterFile("fakeask", []byte(`
adapter: fakeask
name: Fake ask
revision: 1
match: { agents: [fakeask] }
capabilities: [chat, needs.questions]
actions:
  answer: { builtin: claude_ask, stability: documented }
`))
}

// countingAsk counts the answers a question hook took, or that were typed.
type countingAsk struct {
	fakeApprovals
	mu        sync.Mutex
	hookWaits bool
	sent      int
	// during runs while the answer is under way.
	during func()
}

func (a *countingAsk) duringAnswer() {
	a.mu.Lock()
	during := a.during
	a.during = nil
	a.mu.Unlock()
	if during != nil {
		during()
	}
}

func (a *countingAsk) AnswerQuestion(string, []string, map[string]string) bool {
	a.duringAnswer()
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.hookWaits {
		a.sent++
	}
	return a.hookWaits
}

func (a *countingAsk) AnswerAsk(context.Context, string, []approval.AskAnswer) error {
	a.duringAnswer()
	a.mu.Lock()
	defer a.mu.Unlock()
	a.sent++
	return nil
}

// memoryRig is a question answered one way: by a hook, a call to the
// agent's server, or keys.
type memoryRig struct {
	ask    *countingAsk
	e      *Engine
	s      *sess
	id     string
	target string
	sent   func() int
}

func question(target string, at time.Time, answered bool) harness.Item {
	it := harness.Item{ID: target, Kind: harness.KindQuestion, At: at, Question: &harness.QuestionBody{Questions: []harness.Question{
		{ID: "a", Prompt: "Overwrite?", AllowText: true, Options: []harness.Choice{{ID: "y", Label: "Yes"}, {ID: "n", Label: "No"}}}}}}
	if answered {
		it.Question.Answered = map[string][]string{"a": {"y"}}
	}
	return it
}

var asked = time.Unix(100, 0)

func newMemoryRig(t *testing.T, way, id string) *memoryRig {
	t.Helper()
	r := &memoryRig{id: id}
	if way == "call" {
		r.target = "frm_9~ses_1"
		e, sent := formEngine(t, id, question(r.target, asked, false))
		r.e, r.sent = e, func() int { return strings.Count(sent(), "\n") }
	} else {
		r.target = "toolu_9"
		ask := &countingAsk{hookWaits: way == "hook"}
		r.ask = ask
		home := t.TempDir()
		r.e = New(Config{
			Sessions: fakeSessions{id: session.Session{ID: id, Agent: "fakeask", Managed: true, Cwd: home, Command: []string{"fakeask"}}},
			Typist:   &seqPane{}, Marker: &fakeMarker{}, Home: home, Approvals: ask,
			LoginPath: func(context.Context) string { return "/bin:/usr/bin" },
			Log:       &Log{NewEpoch: func() string { return "e1" }},
			Scale:     0.1,
		})
		t.Cleanup(func() { r.e.Forget(id) })
		r.sent = func() int { ask.mu.Lock(); defer ask.mu.Unlock(); return ask.sent }
	}
	s, err := r.e.served(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	r.s = s
	r.publish(question(r.target, asked, false))
	return r
}

func (r *memoryRig) publish(items ...harness.Item) {
	r.s.mu.Lock()
	r.s.publishLocked(items, nil)
	r.s.mu.Unlock()
}

func (r *memoryRig) answer(t *testing.T) harness.ActionResult {
	t.Helper()
	res, err := r.e.Act(context.Background(), harness.ActionRequest{Session: r.id, Action: harness.ActionAnswer, Target: r.target,
		Args: map[string]json.RawMessage{"answers": json.RawMessage(`{"a":["y"]}`)}})
	if err != nil {
		t.Fatal(err)
	}
	return res
}

// forEachWay runs a case for a hook, a call and a typed answer.
func forEachWay(t *testing.T, name string, run func(t *testing.T, r *memoryRig)) {
	for i, way := range []string{"hook", "call", "keys"} {
		t.Run(way, func(t *testing.T) {
			run(t, newMemoryRig(t, way, "s_mem"+name+string(rune('a'+i))))
		})
	}
}

func applied(t *testing.T, res harness.ActionResult) {
	t.Helper()
	if res.Result != harness.ResultApplied {
		t.Fatalf("answer %+v", res)
	}
}

func refused(t *testing.T, res harness.ActionResult) {
	t.Helper()
	if res.Result != harness.ResultFailed || res.Reason != harness.ReasonAnswered {
		t.Fatalf("answer %+v, want refused as answered", res)
	}
}

// While the agent has not recorded the first answer, a second is held back.
func TestASecondAnswerWaitsForTheRecord(t *testing.T) {
	forEachWay(t, "wait", func(t *testing.T, r *memoryRig) {
		applied(t, r.answer(t))
		refused(t, r.answer(t))
		if n := r.sent(); n != 1 {
			t.Fatalf("sent %d", n)
		}
	})
}

// The agent asks the very same question again under the same id after it
// recorded the first answer: it is answered again.
func TestTheSameQuestionAskedAgainIsAnswered(t *testing.T) {
	forEachWay(t, "again", func(t *testing.T, r *memoryRig) {
		applied(t, r.answer(t))
		r.publish(question(r.target, asked, true))
		r.publish(question(r.target, asked, false))
		applied(t, r.answer(t))
		if n := r.sent(); n != 2 {
			t.Fatalf("sent %d", n)
		}
	})
}

// Asked anew without a recorded answer in between: a new question.
func TestAQuestionAskedAnewIsAnswered(t *testing.T) {
	forEachWay(t, "anew", func(t *testing.T, r *memoryRig) {
		applied(t, r.answer(t))
		r.publish(question(r.target, asked.Add(time.Minute), false))
		applied(t, r.answer(t))
	})
}

// A question gone from the record takes the memory with it.
func TestAQuestionGoneIsForgotten(t *testing.T) {
	forEachWay(t, "gone", func(t *testing.T, r *memoryRig) {
		applied(t, r.answer(t))
		// Out of the record, as an item past the log's bound is.
		r.e.log.Forget(r.id)
		if r.e.answeredHere(r.s, r.target) {
			t.Fatal("a gone question still counts as answered")
		}
		r.publish(question(r.target, asked, false))
		applied(t, r.answer(t))
	})
}

// The chat starting over, the agent restarted or exiting, or its endpoint
// replaced: what was answered before does not stand for what asks now.
func TestAnotherRunOfTheAgentIsAnsweredAgain(t *testing.T) {
	for name, change := range map[string]func(r *memoryRig){
		"conv":     func(r *memoryRig) { r.s.mu.Lock(); r.s.convGen++; r.s.mu.Unlock() },
		"relaunch": func(r *memoryRig) { r.s.mu.Lock(); r.s.relaunchedAt = time.Now(); r.s.mu.Unlock() },
		"exit":     func(r *memoryRig) { r.s.exits.Add(1) },
		"endpoint": func(r *memoryRig) {
			r.e.eps.mu.Lock()
			if r.e.eps.byID == nil {
				r.e.eps.byID = map[string]endpoint{}
			}
			r.e.eps.byID[r.id] = endpoint{generation: "next"}
			r.e.eps.mu.Unlock()
		},
	} {
		t.Run(name, func(t *testing.T) {
			forEachWay(t, name[:3], func(t *testing.T, r *memoryRig) {
				applied(t, r.answer(t))
				change(r)
				applied(t, r.answer(t))
			})
		})
	}
}

// An agent that never records the answer: after answerMemory a person may
// answer again.
func TestAnAnswerNeverRecordedMayBeGivenAgain(t *testing.T) {
	old := answerMemory
	answerMemory = 50 * time.Millisecond
	t.Cleanup(func() { answerMemory = old })
	forEachWay(t, "time", func(t *testing.T, r *memoryRig) {
		applied(t, r.answer(t))
		refused(t, r.answer(t))
		time.Sleep(60 * time.Millisecond)
		applied(t, r.answer(t))
	})
}

// The memory lives with the session, not the process.
func TestAForgottenSessionForgetsItsAnswers(t *testing.T) {
	r := newMemoryRig(t, "call", "s_memforget")
	applied(t, r.answer(t))
	r.e.Forget(r.id)
	s, err := r.e.served(context.Background(), r.id)
	if err != nil {
		t.Fatal(err)
	}
	if len(s.answered) != 0 {
		t.Fatalf("answers kept %v", s.answered)
	}
}

// The workspace calls the engine with the session's answer lock already
// held. Its answer is remembered and checked like any other: version 1
// right after it, before the record arrived, sends nothing, and the other
// way round.
func TestAnAnswerUnderAHeldLockIsRemembered(t *testing.T) {
	for _, first := range []string{"workspace", "version 1"} {
		t.Run(first, func(t *testing.T) {
			r := newMemoryRig(t, "call", "s_memheld"+first[:1])
			workspace := func() harness.ActionResult {
				ctx, release, err := panelock.AcquireAnswers(context.Background(), r.id)
				if err != nil {
					t.Fatal(err)
				}
				defer release()
				res, err := r.e.Act(ctx, harness.ActionRequest{Session: r.id, Action: harness.ActionAnswer, Target: r.target,
					Args: map[string]json.RawMessage{"answers": json.RawMessage(`{"a":["y"]}`)}})
				if err != nil {
					t.Fatal(err)
				}
				return res
			}
			if first == "workspace" {
				applied(t, workspace())
				refused(t, r.answer(t))
			} else {
				applied(t, r.answer(t))
				refused(t, workspace())
			}
			if n := r.sent(); n != 1 {
				t.Fatalf("sent %d", n)
			}
		})
	}
}

// The question is asked again, or the endpoint replaced, while an answer
// to it is under way: the new question is not the one it answered.
func TestWhatChangesDuringTheCallIsNotMarkedAnswered(t *testing.T) {
	for name, during := range map[string]func(r *memoryRig){
		"asked again": func(r *memoryRig) {
			r.publish(question(r.target, asked, true))
			r.publish(question(r.target, asked, false))
		},
		"endpoint": func(r *memoryRig) {
			r.e.eps.mu.Lock()
			if r.e.eps.byID == nil {
				r.e.eps.byID = map[string]endpoint{}
			}
			r.e.eps.byID[r.id] = endpoint{generation: "next"}
			r.e.eps.mu.Unlock()
		},
	} {
		t.Run(name, func(t *testing.T) {
			// A hook and keys: a call to the server has no moment to step in.
			for i, way := range []string{"hook", "keys"} {
				t.Run(way, func(t *testing.T) {
					r := newMemoryRig(t, way, "s_memdur"+name[:1]+string(rune('a'+i)))
					r.ask.mu.Lock()
					r.ask.during = func() { during(r) }
					r.ask.mu.Unlock()
					applied(t, r.answer(t))
					applied(t, r.answer(t))
				})
			}
		})
	}
}

// The question closes while the workspace holds the answer lock: the call
// to the agent's server is not made, as the hook's way already is not.
func TestACallToAClosedQuestionIsNotMade(t *testing.T) {
	r := newMemoryRig(t, "call", "s_memfence1")
	ctx, release, err := panelock.AcquireAnswers(context.Background(), r.id)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	r.publish(question(r.target, asked, true))
	res, err := r.e.Act(WithoutKeys(ctx), harness.ActionRequest{Session: r.id, Action: harness.ActionAnswer, Target: r.target,
		Args: map[string]json.RawMessage{"answers": json.RawMessage(`{"a":["y"]}`)}})
	if err != nil {
		t.Fatal(err)
	}
	if res.Result == harness.ResultApplied || r.sent() != 0 {
		t.Fatalf("answer %+v, sent %d", res, r.sent())
	}
}
