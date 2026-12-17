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

// answeredOnThePhone checks that the question's requests closed as the
// phone's answer: one did, and none as answered at the desk. An ask the
// engine offered before the dialog was found on screen is withdrawn
// (gone): nobody answered it.
func answeredOnThePhone(t *testing.T, st enginetest.State) {
	t.Helper()
	phone := 0
	for _, got := range resolutions(st) {
		switch got {
		case wire.ResolutionPhone:
			phone++
		case wire.ResolutionGone:
		default:
			t.Errorf("approval closed as %q, want %q (all: %v)", got, wire.ResolutionPhone, resolutions(st))
		}
	}
	if phone == 0 {
		t.Errorf("no approval closed as answered on the phone (all: %v)", resolutions(st))
	}
}

// ompAnswerFromThePhone opens omp's ask dialog, finds it on screen once
// seen is true, answers it from the phone and returns the chat after.
func ompAnswerFromThePhone(t *testing.T, seen func(r *enginetest.Rig) bool) enginetest.State {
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
	deadline := time.Now().Add(support.FileLimit)
	for !seen(r) {
		if time.Now().After(deadline) {
			t.Fatal("the dialog was not ready to be found")
		}
		time.Sleep(10 * time.Millisecond)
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
	return r.SettleUntil(support.FileLimit, func(st enginetest.State) bool {
		return st.Mission.Summary.NeedsYou == 0 && len(resolutions(st)) > 0
	})
}

// A question answered from the phone closes the approval the dialog opened
// as answered on the phone, not at the desk, even though the screen watcher
// reads the dialog gone after the keys.
func TestOMPQuestionAnsweredFromThePhoneIsNotADeskAnswer(t *testing.T) {
	t.Parallel()
	answeredOnThePhone(t, ompAnswerFromThePhone(t, func(*enginetest.Rig) bool { return true }))
}

// The same when the engine offered the question as an ask before the
// watcher found its dialog: the dialog's request takes over, and the ask
// it withdraws was answered by nobody, not at the desk.
func TestOMPQuestionOfferedBeforeItsDialogIsNotADeskAnswer(t *testing.T) {
	t.Parallel()
	answeredOnThePhone(t, ompAnswerFromThePhone(t, func(r *enginetest.Rig) bool {
		for _, a := range r.Pending() {
			if a.Source == wire.SourceAsk {
				return true
			}
		}
		return false
	}))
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
	answeredOnThePhone(t, st)
}
