package tape

import (
	"testing"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/e2e/support"
)

// The engine takes an approval's close on a goroutine of its own
// (engine.Observe), so the scenario must see the chat show the approval
// resolved before the agent writes on. Otherwise the agent's next row can
// take its Seq first, and two runs of the scenario give two tapes. The
// close is held back here until the scenario waits for it, which is the
// latest real scheduling can run it.
func TestApprovalAnsweredResolvesBeforeTheTurnGoesOn(t *testing.T) {
	support.Heavy(t)
	holdCloses = true
	t.Cleanup(func() { holdCloses = false })
	w, err := approvalAnswered(t, "codex")
	if sk, ok := err.(Skip); ok {
		t.Skip(string(sk))
	}
	if err != nil {
		t.Fatal(err)
	}
	var reqID string
	for _, it := range w.Rig.Read().Items {
		if it.Kind == harness.KindApproval && it.Approval != nil {
			reqID = it.Approval.RequestID
		}
	}
	if reqID == "" {
		t.Fatal("the chat holds no approval")
	}
	// Whatever the scenario left held goes to the engine now.
	st := w.Rig.WaitResolved(reqID, 0)
	var approvalSeq, userSeq int64
	for _, it := range st.Items {
		switch {
		case it.Approval != nil && it.Approval.RequestID == reqID:
			approvalSeq = it.Seq
		case it.Kind == harness.KindUser:
			userSeq = max(userSeq, it.Seq)
		}
	}
	if approvalSeq == 0 || userSeq == 0 {
		t.Fatalf("approval seq %d, newest user seq %d: the chat lacks one", approvalSeq, userSeq)
	}
	if approvalSeq > userSeq {
		t.Errorf("the approval was resolved (seq %d) after the agent wrote on (user seq %d): the scenario ended the turn before the engine took the close", approvalSeq, userSeq)
	}
}
