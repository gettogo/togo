package dispatch

import (
	"context"
	"sync"
	"testing"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/engine"
	"github.com/gettogo/togo/helper/internal/panelock"
	"github.com/gettogo/togo/helper/internal/wire/workspace"
	"github.com/gettogo/togo/helper/internal/workspace/store"
)

// seqAgent is the engine whose question item reads differently from one
// read to the next: reads[i] on the i-th read, the last one from then on.
type seqAgent struct {
	*fakeAgent
	mu    sync.Mutex
	reads []engine.Question
	n     int
}

func (a *seqAgent) QuestionAt(ctx context.Context, session, _ string) (engine.Question, bool) {
	if !panelock.HoldsAnswers(ctx, session) {
		return engine.Question{}, false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	q := a.reads[min(a.n, len(a.reads)-1)]
	a.n++
	return q, true
}

// The question changes between two reads under the lock: what the answer
// was admitted for is the first, and it never goes to the second.
func TestThePinIsWhatThePersonSaw(t *testing.T) {
	r := newAnswerRig(t, "live")
	seen := askedWhen(asShown(engine.Question{First: "0", Open: true, Print: "seen"}), askedAt)
	other := askedWhen(asShown(engine.Question{First: "different", Open: true, Print: "other"}), askedAt)
	agent := &seqAgent{fakeAgent: r.agent, reads: []engine.Question{seen, other}}
	r.svc.SetAnswers(r.apr, agent)
	r.answer(t, "k3", "once")
	if n := r.agent.sent(); n != 0 {
		t.Fatalf("%d answers reached the agent: %s", n, r.agent.calls[0].Args["answers"])
	}
}

// The question item under the lock asks something other than the person
// was shown, before the store has caught up: nothing is admitted.
func TestAQuestionNotTheOneShownIsNotAnswered(t *testing.T) {
	for name, q := range map[string]engine.Question{
		"prompt": func() engine.Question {
			q := asShown(engine.Question{First: "0", Open: true})
			q.Prompt = "Delete everything?"
			return q
		}(),
		"label": func() engine.Question {
			q := askedWhen(asShown(engine.Question{First: "0", Open: true}), askedAt)
			q.Options = []harness.Choice{{ID: "once", Label: "Always"}, {ID: "deny", Label: "Deny"}}
			return q
		}(),
	} {
		t.Run(name, func(t *testing.T) {
			r := newAnswerRig(t, "live")
			r.agent.q = q
			wantState(t, r.answer(t, "k3", "once"), "refused", requestChanged)
			if n := r.agent.sent(); n != 0 {
				t.Fatalf("%d answers reached the agent", n)
			}
		})
	}
}

// The last look before the call finds the question closed, with the same
// first question and print: nothing goes.
func TestTheLastLookChecksTheQuestionIsStillOpen(t *testing.T) {
	r := newAnswerRig(t, "live")
	seen := askedWhen(asShown(engine.Question{First: "0", Open: true, Print: "seen"}), askedAt)
	closed := seen
	closed.Open, closed.Answered = false, true
	agent := &seqAgent{fakeAgent: r.agent, reads: []engine.Question{seen}}
	r.svc.beforeCall = func() {
		agent.mu.Lock()
		agent.reads = []engine.Question{closed}
		agent.n = 0
		agent.mu.Unlock()
	}
	r.svc.SetAnswers(r.apr, agent)
	r.answer(t, "k3", "once")
	wantState(t, r.receipt(t, "k3"), "refused", answeredElsewhere)
	if n := r.agent.sent(); n != 0 {
		t.Fatalf("%d answers reached the agent", n)
	}
}

// The form gains a second question, or takes several choices, or no
// longer takes an answer from here, before the store has caught up: the
// one answer the person gave is for none of these.
func TestAnAnswerIsOnlyForTheWholeFormShown(t *testing.T) {
	for name, change := range map[string]func(engine.Question) engine.Question{
		"second question": func(q engine.Question) engine.Question { return withForm(q, 2, false, true) },
		"several choices": func(q engine.Question) engine.Question { return withForm(q, 1, true, true) },
		"not answerable":  func(q engine.Question) engine.Question { return withForm(q, 1, false, false) },
	} {
		t.Run(name, func(t *testing.T) {
			r := newAnswerRig(t, "live")
			r.agent.q = change(r.agent.q)
			r.answer(t, "k3", "once")
			if n := r.agent.sent(); n != 0 {
				t.Fatalf("%d answers reached the agent", n)
			}
		})
	}
}

// lastLook is the engine whose question reads open once after the claim
// and closed from then on; it remembers what its last read said.
type lastLook struct {
	seqAgent
	lastOpen bool
	calledOn []bool
}

func (a *lastLook) QuestionAt(ctx context.Context, session, target string) (engine.Question, bool) {
	q, ok := a.seqAgent.QuestionAt(ctx, session, target)
	a.mu.Lock()
	a.lastOpen = ok && q.Open && !q.Answered
	a.mu.Unlock()
	return q, ok
}

// The call goes only right after a read that found the question open: a
// read that found it closed is never followed by the call.
func TestTheCallFollowsOnlyAReadThatFoundTheQuestionOpen(t *testing.T) {
	r := newAnswerRig(t, "live")
	seen := askedWhen(asShown(engine.Question{First: "0", Open: true, Print: "seen"}), askedAt)
	closed := seen
	closed.Open, closed.Answered = false, true
	agent := &lastLook{seqAgent: seqAgent{fakeAgent: r.agent, reads: []engine.Question{seen}}}
	r.svc.beforeCall = func() {
		agent.mu.Lock()
		agent.reads, agent.n = []engine.Question{seen, closed}, 0
		agent.mu.Unlock()
	}
	r.agent.act = func() {
		agent.mu.Lock()
		agent.calledOn = append(agent.calledOn, agent.lastOpen)
		agent.mu.Unlock()
	}
	r.svc.SetAnswers(r.apr, agent)
	r.answer(t, "k3", "once")
	for _, open := range agent.calledOn {
		if !open {
			t.Fatal("the call followed a read that found the question closed")
		}
	}
}

// The route stops taking the choice after its answer was claimed, the
// question itself unchanged: the claim stands in the record, and the last
// look keeps the answer from going.
func TestAChoiceNoLongerTakenGetsNoAnswer(t *testing.T) {
	r := newAnswerRig(t, "live")
	read := func(picks ...string) {
		t.Helper()
		yes := true
		if err := r.db.RecordReading(t.Context(), store.Reading{ConversationID: "chat", Requests: []store.RequestUpdate{{RunNative: "u1", Native: "q1",
			Question: "Run the tests?", ResponseMode: "live", State: "open", Action: workspace.Action{Kind: "question", Target: "shop"}, Picks: picks,
			Choices: []workspace.Choice{{ID: "once", Label: "Once"}, {ID: "deny", Label: "Deny"}, {ID: "text", Label: "Reply", AcceptsText: &yes}}}}}); err != nil {
			t.Fatal(err)
		}
	}
	read("once", "deny")
	r.request = r.find(t, "q1")
	r.svc.beforeCall = func() { read("deny") }
	r.answer(t, "k1", "once")
	wantState(t, r.receipt(t, "k1"), "withdrawn", requestChanged)
	if n := r.agent.sent(); n != 0 {
		t.Fatalf("%d answers went out", n)
	}
}
