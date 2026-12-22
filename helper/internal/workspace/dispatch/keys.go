package dispatch

import (
	"cmp"
	"context"
	"encoding/json"
	"time"

	"github.com/gettogo/togo/helper/internal/approval"
	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/engine"
	"github.com/gettogo/togo/helper/internal/workspace/store"
	"github.com/gettogo/togo/helper/internal/workspace/terminal"
)

// OMP takes no answer by a hook or a call: its question is answered with
// keys, by the driver version 1 uses, which saves its doubt before the
// first key and reads the screen after each. The workspace adds that the
// screen shows the pinned question and nothing besides before every key.

// keysWait bounds such an answer from its claim: the pane lease, a look
// around the form of up to three seconds, the keys, and the wait for OMP
// to record the answer.
const keysWait = 30 * time.Second

// pinKeys keeps the one question the keys are for, or says why there is
// none to type for.
func (t *target) pinKeys(q engine.Question, in store.Answer) string {
	if q.FormAdapter != t.agent || len(q.Fields) != 1 || !terminal.FormAvailable(q.FormAdapter, terminal.QuestionForm(q.Fields)) {
		return "terminal_only"
	}
	t.field = harness.Clone(q.Fields[0])
	option := in.ChoiceID
	if in.Answers != nil && len(*in.Answers) == 1 && len((*in.Answers)[0].OptionIDs) == 1 {
		option = (*in.Answers)[0].OptionIDs[0]
	}
	if option == "" || in.Text != "" {
		return "" // words, or no answer: refused with their own reason (pinForm)
	}
	return terminal.ProvableChoice(t.agent, t.field, option)
}

// sendKeys types the answer. Like sendTyped, once claimed it is not cut
// short by the caller going away.
func sendKeys(ctx context.Context, t target, answers json.RawMessage, option string, eng Answerer) (store.AnswerOutcome, string) {
	typing, cancel := context.WithTimeout(context.WithoutCancel(ctx), keysWait)
	defer cancel()
	typing = approval.WithDialog(engine.WithQuestion(typing, t.print), func(screen string) bool {
		return terminal.ShowsQuestion(t.agent, t.field, option, screen)
	})
	res, err := eng.Act(typing, harness.ActionRequest{Session: t.session, Action: harness.ActionAnswer,
		Target: t.native, Args: map[string]json.RawMessage{"answers": answers}})
	switch {
	case err != nil:
		return failed(err)
	case res.Result == harness.ResultApplied:
		// The dialog left after our keys. Who answered it, the record says.
		return store.AnswerSent, ""
	case res.Reason == harness.ReasonDoubt:
		return store.AnswerAmbiguous, ""
	case res.Reason == harness.ReasonAnswered:
		return store.AnswerElsewhere, ""
	case res.Reason == harness.ReasonClosed:
		return store.AnswerNotSent, requestClosed
	case res.Reason == harness.ReasonChanged:
		return store.AnswerNotSent, requestChanged
	case res.Reason == harness.ReasonUntied:
		return store.AnswerNotSent, answerUntied
	}
	// Any other end came before the first key: one after it is a doubt.
	return store.AnswerNotSent, cmp.Or(res.Message, requestClosed)
}
