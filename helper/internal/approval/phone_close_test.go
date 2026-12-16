package approval

import (
	"context"
	"testing"

	"github.com/gettogo/togo/helper/internal/detect"
	"github.com/gettogo/togo/helper/internal/wire"
)

const askQuestion = "What should I work on next?"

// The request of the dialog the phone answers is closed as the phone's.
func TestAnswerChoiceClosesTheDialogsRequestAsPhone(t *testing.T) {
	fastAsk(t)
	sim := newChoiceSim(simQ{askQuestion, false, []string{"Bug fixes", "New feature"}})
	st, pub := newStore(t, sim)
	screen, _ := sim.CapturePane(context.Background(), "")
	pr, ok := detect.Detect(screen)
	if !ok {
		t.Fatal("the dialog is no prompt")
	}
	st.PromptSeen(context.Background(), sess, pr)
	if err := st.AnswerChoice(context.Background(), sess, []AskAnswer{{Prompt: askQuestion, Labels: []string{"New feature"}}}); err != nil {
		t.Fatal(err)
	}
	if got := pub.closed(); len(got) != 1 || got[0] != wire.ResolutionPhone || len(st.Pending(sess)) != 0 {
		t.Errorf("closed %v, pending %d; want [phone] and none", got, len(st.Pending(sess)))
	}
}

// A request that is not the dialog being answered (an older one, still
// waiting at the terminal) is left open and is never marked as answered
// on the phone.
func TestAnswerChoiceLeavesAnotherRequestAlone(t *testing.T) {
	fastAsk(t)
	sim := newChoiceSim(simQ{askQuestion, false, []string{"Bug fixes", "New feature"}})
	st, pub := newStore(t, sim)
	other, _ := detect.Detect(menu)
	st.PromptSeen(context.Background(), sess, other)
	if err := st.AnswerChoice(context.Background(), sess, []AskAnswer{{Prompt: askQuestion, Labels: []string{"New feature"}}}); err != nil {
		t.Fatal(err)
	}
	if got := pub.closed(); len(got) != 0 || len(st.Pending(sess)) != 1 {
		t.Errorf("closed %v, pending %d; want none and the older request", got, len(st.Pending(sess)))
	}
}

// omp's form is confirmed after the pane is given back. An approval that
// opens meanwhile (the agent's next tool) is a live request: it stays open
// and is not marked as the phone's.
func TestFormAnswerDoesNotCloseAnApprovalThatOpensWhileConfirming(t *testing.T) {
	fastAsk(t)
	sim := colorFormKept()
	st, pub := newStore(t, sim)
	answers := []AskAnswer{{Prompt: "Which color should the button be?", Labels: []string{"Red"}}, {Prompt: "Button text", Keep: true}}
	opened, checks := false, 0
	err := st.AnswerChoiceOpen(context.Background(), sess, answers, func() bool {
		checks++
		if sim.closed && !opened {
			opened = true
			next, _ := detect.Detect(menu)
			st.PromptSeen(context.Background(), sess, next)
		}
		return !opened || checks < 5
	})
	if err != nil {
		t.Fatal(err)
	}
	if !opened {
		t.Fatal("the form was never confirmed")
	}
	if got := pub.closed(); len(got) != 0 || len(st.Pending(sess)) != 1 {
		t.Errorf("closed %v, pending %d; want none and the new approval", got, len(st.Pending(sess)))
	}
}
