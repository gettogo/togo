package engine

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/panelock"
)

func plainQuestion(prompt string) harness.Item {
	return harness.Item{ID: "frm_9~ses_1", Kind: harness.KindQuestion, Question: &harness.QuestionBody{Questions: []harness.Question{
		{ID: "a", Prompt: prompt, AllowText: true}}}}
}

// A call to the agent's server has no screen to check: the second of two
// answers to the same question is refused with the reply an answered
// question gets, and nothing is sent twice.
func TestASecondAnswerToTheSameQuestionIsNotSent(t *testing.T) {
	t.Parallel()
	const id = "s_answerlk01"
	e, sent := formEngine(t, id, plainQuestion("Which branch?"))
	if res := answerForm(t, e, id, "frm_9~ses_1", `{"a":["main"]}`); res.Result != harness.ResultApplied {
		t.Fatalf("first answer %+v", res)
	}
	res := answerForm(t, e, id, "frm_9~ses_1", `{"a":["next"]}`)
	if res.Result != harness.ResultFailed || res.Message != "The question was already answered" {
		t.Fatalf("second answer %+v", res)
	}
	if got := sent(); got != `{"a":"main"}`+"\n" {
		t.Fatalf("sent %q", got)
	}
}

// The agent asking again under the same id is a new question.
func TestAQuestionAskedAgainUnderItsIDIsAnswered(t *testing.T) {
	t.Parallel()
	const id = "s_answerlk02"
	e, sent := formEngine(t, id, plainQuestion("Which branch?"))
	answerForm(t, e, id, "frm_9~ses_1", `{"a":["main"]}`)
	s, err := e.served(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	s.publishLocked([]harness.Item{plainQuestion("Which tag?")}, nil)
	s.mu.Unlock()
	if res := answerForm(t, e, id, "frm_9~ses_1", `{"a":["v2"]}`); res.Result != harness.ResultApplied {
		t.Fatalf("answer to the new question %+v", res)
	}
	if got := strings.Count(sent(), "\n"); got != 2 {
		t.Fatalf("sent %q", sent())
	}
}

// An answer waits while another answer to the session is under way, from
// the Lock Screen, the Watch or the workspace, and sends nothing if it
// gives up first.
func TestAnAnswerWaitsForTheSessionsAnswerLock(t *testing.T) {
	t.Parallel()
	const id = "s_answerlk03"
	e, sent := formEngine(t, id, plainQuestion("Which branch?"))
	_, release, err := panelock.AcquireAnswers(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	_, err = e.Act(ctx, harness.ActionRequest{Session: id, Action: harness.ActionAnswer, Target: "frm_9~ses_1",
		Args: map[string]json.RawMessage{"answers": json.RawMessage(`{"a":["main"]}`)}})
	if !errors.Is(err, panelock.ErrBusy) {
		t.Fatalf("answer while another was under way: %v, want ErrBusy", err)
	}
	release()
	if got := sent(); got != "" {
		t.Fatalf("sent %q", got)
	}
	if res := answerForm(t, e, id, "frm_9~ses_1", `{"a":["main"]}`); res.Result != harness.ResultApplied {
		t.Fatalf("answer once the lock was free %+v", res)
	}
}
