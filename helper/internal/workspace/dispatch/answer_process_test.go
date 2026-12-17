package dispatch

import (
	"context"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/workspace/store"
	"github.com/gettogo/togo/helper/internal/workspace/terminal"
)

// answerProcess is the agent process the rig's binding names: an answer
// goes only to a process that is known.
var answerProcess = terminal.Incarnation{PID: 41, Started: time.Unix(4, 0)}

// askedAt is when the rig's question q1 was asked, as its item says.
var askedAt = time.Unix(1000, 0).UTC()

// recordAsked records q1's message, its item saying when it was asked.
func (r *answerRig) recordAsked(t *testing.T) {
	t.Helper()
	if err := r.db.RecordReading(context.Background(), store.Reading{ConversationID: "chat", Feed: "asked", Identity: "a1", From: 0, To: 1,
		Messages: []store.SourceMessage{{Key: "m-q1", Author: "agent", State: "complete", RequestNative: "q1", RunNative: "u1",
			Item: &harness.Item{ID: "q1", Kind: harness.KindQuestion, At: askedAt, Question: &harness.QuestionBody{
				Questions: []harness.Question{{ID: "0", Prompt: "Run the tests?"}}}}}}}); err != nil {
		t.Fatal(err)
	}
}

// After a helper restart the binding comes back with another agent
// process, which asks the same question under the same id: the person
// answered the one asked before, which no longer waits.
func TestAnAnswerIsNotSentToAnotherProcessAfterARestart(t *testing.T) {
	r := newAnswerRig(t, "live")
	r.svc.Close()
	binder := &readBack{testRoster: r.roster, unknown: time.Now().Add(300 * time.Millisecond)}
	r.svc = Start(t.Context(), r.db, nil, binder, r.roster)
	r.svc.SetAnswers(r.apr, r.agent)
	t.Cleanup(r.svc.Close)
	go func() {
		time.Sleep(150 * time.Millisecond)
		r.agent.mu.Lock()
		r.agent.q = askedWhen(r.agent.q, askedAt.Add(time.Second))
		r.agent.mu.Unlock()
		r.roster.set(Binding{terminal.Binding{ConversationID: "chat", Generation: "g", SessionID: answerSession, Agent: "codex",
			Availability: "online", OpenRequests: []string{"q1"}, Unanswerable: map[string]string{},
			Incarnation: terminal.Incarnation{PID: 42, Started: time.Unix(5, 0)}}})
	}()
	r.answer(t, "k3", "once")
	if n := r.agent.sent(); n != 0 {
		t.Fatalf("%d answers reached the agent", n)
	}
}

// The binding says another generation than the one the request was
// recorded under: refused before anything is sent.
func TestAnAnswerNeedsTheGenerationTheRequestWasRecordedUnder(t *testing.T) {
	r := newAnswerRig(t, "live")
	if err := r.db.RecordReading(context.Background(), store.Reading{ConversationID: "chat",
		Conversation: &store.ConversationUpdate{Generation: "g2"}}); err != nil {
		t.Fatal(err)
	}
	r.roster.set(Binding{terminal.Binding{Incarnation: answerProcess, ConversationID: "chat", Generation: "g2", SessionID: answerSession, Agent: "codex",
		Availability: "online", OpenRequests: []string{"q1"}, Unanswerable: map[string]string{}}})
	q := r.request
	res, err := r.svc.Command(t.Context(), "owner", "k3", store.Answer{ConversationID: "chat", Generation: "g2", RunID: q.RunID,
		RequestID: q.ID, RequestRev: q.Rev, ChoiceID: "once"})
	if err != nil || res.State != "refused" {
		t.Fatalf("answer %+v %v", res, err)
	}
	if n := r.agent.sent(); n != 0 {
		t.Fatalf("%d answers reached the agent", n)
	}
}
