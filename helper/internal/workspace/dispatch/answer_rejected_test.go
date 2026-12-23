package dispatch

import (
	"testing"

	"github.com/gettogo/togo/helper/internal/approval"
	"github.com/gettogo/togo/helper/internal/harness"
)

func TestOnlyAConfirmedRefusalAllowsACorrectedAnswer(t *testing.T) {
	r := newAnswerRig(t, "live")
	r.agent.result = harness.ActionResult{Result: harness.ResultFailed, Reason: harness.ReasonNotSent}
	r.answer(t, "first", "once")
	wantState(t, r.receipt(t, "first"), "withdrawn", approval.TypedUnavailable)
	r.agent.result = harness.ActionResult{Result: harness.ResultFailed, Reason: harness.ReasonDoubt}
	r.request = r.find(t, "q1")
	r.answer(t, "second", "once")
	wantState(t, r.receipt(t, "second"), "uncertain", "delivery_unknown")
	r.request = r.find(t, "q1")
	wantState(t, r.answer(t, "third", "once"), "refused", approval.TypedInDoubt)
	if r.agent.sent() != 2 {
		t.Fatal("expected one correction and no retry after an uncertain reply")
	}
}
