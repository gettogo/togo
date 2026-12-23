package engine

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/approval"
	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/session"
	"github.com/gettogo/togo/helper/internal/tmux"
)

type quietTmux struct{}

func (quietTmux) ListSessions(context.Context) ([]tmux.SessionInfo, error) { return nil, nil }
func (quietTmux) CapturePane(context.Context, string) (string, error)      { return "", nil }
func (quietTmux) SendKeys(context.Context, string, bool, ...string) error  { return nil }
func (quietTmux) PasteText(context.Context, string, string) error          { return nil }

type quietPub struct{}

func (quietPub) Publish(string, *string, any) {}

// hookEngine is Claude's question way with the real approvals store: the
// question item q1 is open and seen.
func hookEngine(t *testing.T, id string) (*Engine, *approval.Store) {
	t.Helper()
	apr := approval.New(approval.Config{Tmux: quietTmux{}, Pub: quietPub{}})
	home := t.TempDir()
	e := New(Config{
		Sessions: fakeSessions{id: session.Session{ID: id, Agent: "fakeask", Managed: true, Cwd: home, Command: []string{"fakeask"}}},
		Typist:   &seqPane{}, Marker: &fakeMarker{}, Home: home, Approvals: apr,
		LoginPath: func(context.Context) string { return "/bin:/usr/bin" },
		Log:       &Log{NewEpoch: func() string { return "e1" }},
		Scale:     0.1,
	})
	t.Cleanup(func() { e.Forget(id) })
	s, err := e.served(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	s.publishLocked([]harness.Item{question("toolu_A", asked, false)}, nil)
	s.mu.Unlock()
	return e, apr
}

// hookFor waits on the question's prompt as a Claude hook does, and says
// what it took.
func hookFor(t *testing.T, apr *approval.Store, id string, wait func(context.Context) ([]string, bool)) <-chan []string {
	t.Helper()
	got := make(chan []string, 1)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go func() {
		a, ok := wait(ctx)
		if ok {
			got <- a
		}
		close(got)
	}()
	for !apr.QuestionWaiting(id) {
		time.Sleep(time.Millisecond)
	}
	return got
}

func answerA(t *testing.T, e *Engine, id string) harness.ActionResult {
	t.Helper()
	return answerAFrom(t, context.Background(), e, id)
}

func answerAFrom(t *testing.T, ctx context.Context, e *Engine, id string) harness.ActionResult {
	t.Helper()
	res, err := e.Act(ctx, harness.ActionRequest{Session: id, Action: harness.ActionAnswer, Target: "toolu_A",
		Args: map[string]json.RawMessage{"answers": json.RawMessage(`{"a":["y"]}`)}})
	if err != nil {
		t.Fatal(err)
	}
	return res
}

// Question A is still open in the record, its hook gone (answered at the
// desk), and Claude asks the same again: that new ask's hook, which names
// no ask, never takes the workspace's answer meant for A.
func TestAnAnswerToOneAskNeverReachesAnother(t *testing.T) {
	const id = "s_hookident1"
	e, apr := hookEngine(t, id)
	time.Sleep(5 * time.Millisecond)
	b := hookFor(t, apr, id, func(ctx context.Context) ([]string, bool) {
		return apr.WaitQuestion(ctx, id, []string{"Overwrite?"})
	})
	res := answerAFrom(t, WithoutKeys(context.Background()), e, id)
	select {
	case got, ok := <-b:
		if ok {
			t.Fatalf("A's answer reached B's hook: %v (%+v)", got, res)
		}
	case <-time.After(100 * time.Millisecond):
	}
	if res.Result != harness.ResultFailed || res.Reason != harness.ReasonUntied {
		t.Fatalf("answer %+v, want refused as untied", res)
	}
}

// A hook that named its ask takes only the answer to that ask, whenever it
// began to wait.
func TestAHookNamedForItsAskTakesItsAnswer(t *testing.T) {
	const id = "s_hookident2"
	e, apr := hookEngine(t, id)
	other := hookFor(t, apr, id, func(ctx context.Context) ([]string, bool) {
		return apr.WaitQuestionFor(ctx, id, []string{"Overwrite?"}, "toolu_B")
	})
	if res := answerA(t, e, id); res.Result == harness.ResultApplied {
		t.Fatalf("answer to A with only B's hook waiting: %+v", res)
	}
	select {
	case got, ok := <-other:
		if ok {
			t.Fatalf("B's hook took %v", got)
		}
	case <-time.After(50 * time.Millisecond):
	}

	const id2 = "s_hookident3"
	e2, apr2 := hookEngine(t, id2)
	time.Sleep(5 * time.Millisecond)
	mine := hookFor(t, apr2, id2, func(ctx context.Context) ([]string, bool) {
		return apr2.WaitQuestionFor(ctx, id2, []string{"Overwrite?"}, "toolu_A")
	})
	if res := answerA(t, e2, id2); res.Result != harness.ResultApplied {
		t.Fatalf("answer %+v", res)
	}
	if got := <-mine; len(got) != 1 || got[0] != "Yes" {
		t.Fatalf("A's hook took %v", got)
	}
}

// slowHook is a question hook that was handed the answers but did not read
// them in the time it is given.
type slowHook struct {
	fakeApprovals
	calls int
}

func (h *slowHook) AnswerQuestionFor(string, string, []string, []string, bool) (bool, bool, bool) {
	h.calls++
	return true, false, false
}

// The workspace's answer handed to a hook that has not read it yet may
// still be read: it is not reported as not sent, and no keys follow.
func TestAnAnswerHandedToASlowHookIsNotNotSent(t *testing.T) {
	const id = "s_hookslow01"
	hook := &slowHook{}
	home := t.TempDir()
	e := New(Config{
		Sessions: fakeSessions{id: session.Session{ID: id, Agent: "fakeask", Managed: true, Cwd: home, Command: []string{"fakeask"}}},
		Typist:   &seqPane{}, Marker: &fakeMarker{}, Home: home, Approvals: hook,
		LoginPath: func(context.Context) string { return "/bin:/usr/bin" },
		Log:       &Log{NewEpoch: func() string { return "e1" }},
		Scale:     0.1,
	})
	t.Cleanup(func() { e.Forget(id) })
	s, err := e.served(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	s.publishLocked([]harness.Item{question("toolu_A", asked, false)}, nil)
	s.mu.Unlock()
	res, err := e.Act(WithoutKeys(context.Background()), harness.ActionRequest{Session: id, Action: harness.ActionAnswer, Target: "toolu_A",
		Args: map[string]json.RawMessage{"answers": json.RawMessage(`{"a":["y"]}`)}})
	if err != nil {
		t.Fatal(err)
	}
	if res.Result != harness.ResultFailed || res.Reason != harness.ReasonDoubt {
		t.Fatalf("answer %+v, want an unconfirmed delivery", res)
	}
	if again := answerA(t, e, id); again.Result != harness.ResultFailed || hook.calls != 1 {
		t.Fatalf("another answer reached the slow hook: %+v", again)
	}
}

// A form whose questions read the same cannot be answered by keys either:
// which question a key goes to cannot be told. Nothing is typed.
func TestAFormWithQuestionsAlikeIsNotTyped(t *testing.T) {
	const id = "s_hookalike1"
	ask := &countingAsk{}
	home := t.TempDir()
	e := New(Config{
		Sessions: fakeSessions{id: session.Session{ID: id, Agent: "fakeask", Managed: true, Cwd: home, Command: []string{"fakeask"}}},
		Typist:   &seqPane{}, Marker: &fakeMarker{}, Home: home, Approvals: ask,
		LoginPath: func(context.Context) string { return "/bin:/usr/bin" },
		Log:       &Log{NewEpoch: func() string { return "e1" }},
		Scale:     0.1,
	})
	t.Cleanup(func() { e.Forget(id) })
	s, err := e.served(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	it := question("toolu_A", asked, false)
	it.Question.Questions = append(it.Question.Questions, it.Question.Questions[0])
	it.Question.Questions[1].ID = "b"
	s.mu.Lock()
	s.publishLocked([]harness.Item{it}, nil)
	s.mu.Unlock()
	res, err := e.Act(context.Background(), harness.ActionRequest{Session: id, Action: harness.ActionAnswer, Target: "toolu_A",
		Args: map[string]json.RawMessage{"answers": json.RawMessage(`{"a":["y"],"b":["n"]}`)}})
	if err != nil {
		t.Fatal(err)
	}
	if res.Result == harness.ResultApplied || ask.sent != 0 {
		t.Fatalf("answer %+v, typed %d", res, ask.sent)
	}
}
