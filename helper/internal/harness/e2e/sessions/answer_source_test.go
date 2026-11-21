package sessions

import (
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/e2e/support"
	"github.com/gettogo/togo/helper/internal/harness/enginetest"
	"github.com/gettogo/togo/helper/internal/harness/sessiongen"
	"github.com/gettogo/togo/helper/internal/wire"
)

// resolutions lists how each approval item of the chat closed.
func resolutions(st enginetest.State) []string {
	var out []string
	for _, it := range support.Items(st, support.OfKind(harness.KindApproval)) {
		out = append(out, it.Approval.Resolved)
	}
	return out
}

// A question answered from the phone closes the approval the dialog opened
// as answered on the phone, not at the desk, even though the screen watcher
// reads the dialog gone after the keys.
func TestOMPQuestionAnsweredFromThePhoneIsNotADeskAnswer(t *testing.T) {
	t.Parallel()
	a := newOMPAgent(t, ompNextFocus(), sessiongen.Turn{Say: 30})
	r := a.r
	moved := r.Term.MustCapture(ompAskMoved)
	r.Term.Open(&enginetest.Dialog{Screen: r.Term.MustCapture(ompAskScreen), Next: map[string]enginetest.Screen{"Down": moved}})
	var took string
	r.Term.OnKey = func(d *enginetest.Dialog, key string, _ bool) bool {
		if key == "Enter" && took == "" {
			took = dialogChoice(d)
			if err := a.o.Answer(a.l, took); err != nil {
				t.Error(err)
			}
		}
		return false
	}
	r.Look()
	st := r.SettleUntil(support.FileLimit, func(st enginetest.State) bool {
		return len(support.Items(st, support.OfKind(harness.KindQuestion))) == 1 && st.Mission.Summary.NeedsYou > 0
	})
	q := support.Items(st, support.OfKind(harness.KindQuestion))[0]
	if res, err := r.Act("answer", q.ID, map[string]any{"answers": map[string][]string{"next_focus": {"New feature"}}}); err != nil || res.Result != harness.ResultApplied {
		t.Fatalf("answer: %+v %v", res, err)
	}
	r.Look()
	r.WaitPending(0, 3*time.Second)
	st = r.SettleUntil(support.FileLimit, func(st enginetest.State) bool {
		return st.Mission.Summary.NeedsYou == 0 && len(resolutions(st)) > 0
	})
	for _, got := range resolutions(st) {
		if got != wire.ResolutionPhone {
			t.Errorf("approval closed as %q, want %q (all: %v)", got, wire.ResolutionPhone, resolutions(st))
		}
	}
}

// The same for Claude Code's AskUserQuestion: the answer the phone sent as
// keys settles the engine's own request as answered on the phone.
func TestClaudeQuestionAnsweredFromThePhoneIsNotADeskAnswer(t *testing.T) {
	t.Parallel()
	a := startAsk(t)
	r := a.r
	r.Look()
	if res, err := r.Act(harness.ActionAnswer, a.id, map[string]any{"answers": map[string]any{"q1": []string{"opt1"}, "q2": []string{"opt2"}}}); err != nil || res.Result != harness.ResultApplied {
		t.Fatalf("answer: %+v %v", res, err)
	}
	r.Look()
	st := r.SettleUntil(support.FileLimit, func(st enginetest.State) bool {
		return answeredQuestion(st) && len(r.Pending()) == 0 && len(resolutions(st)) > 0
	})
	for _, got := range resolutions(st) {
		if got != wire.ResolutionPhone {
			t.Errorf("approval closed as %q, want %q (all: %v)", got, wire.ResolutionPhone, resolutions(st))
		}
	}
}
