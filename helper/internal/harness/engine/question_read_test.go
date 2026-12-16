package engine

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/panelock"
)

// The question is asked anew between reading the item and the rest of the
// look: what QuestionAt says all comes from the one item it read.
func TestAQuestionIsReadOnce(t *testing.T) {
	r := newMemoryRig(t, "call", "s_readonce1")
	ctx, release, err := panelock.AcquireAnswers(context.Background(), r.id)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	before := question(r.target, asked, false)
	changed := question(r.target, asked.Add(time.Minute), false)
	changed.Question.Questions[0].Prompt = "Delete everything?"
	afterQuestionRead = func() {
		afterQuestionRead = nil
		r.publish(changed)
	}
	defer func() { afterQuestionRead = nil }()
	q, ok := r.e.QuestionAt(ctx, r.id, r.target)
	if !ok || q.Prompt != "Overwrite?" || q.Print != printOf(before) || !q.At.Equal(asked) {
		t.Fatalf("one look mixed two items: prompt %q, at %v, print of the first %v", q.Prompt, q.At, q.Print == printOf(before))
	}
}

// An answer pinned to the question as the person saw it goes to nothing
// else: asked anew under the same id since, it is refused as changed and
// nothing is sent, by a hook, a call or keys.
func TestAnAnswerGoesOnlyToThePinnedQuestion(t *testing.T) {
	forEachWay(t, "pin", func(t *testing.T, r *memoryRig) {
		pinned := printOf(question(r.target, asked, false))
		r.publish(question(r.target, asked.Add(time.Minute), false))
		res, err := r.e.Act(WithQuestion(context.Background(), pinned), harness.ActionRequest{Session: r.id, Action: harness.ActionAnswer,
			Target: r.target, Args: map[string]json.RawMessage{"answers": json.RawMessage(`{"a":["y"]}`)}})
		if err != nil {
			t.Fatal(err)
		}
		if res.Reason != harness.ReasonChanged || r.sent() != 0 {
			t.Fatalf("answer %+v, sent %d", res, r.sent())
		}
	})
}
