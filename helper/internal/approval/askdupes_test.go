package approval

import (
	"context"
	"testing"
)

// Two options of one question read the same, and the answer does not say
// which: nothing is typed.
func TestAnAskAnswerThatDoesNotSayWhichOfTwoTypesNothing(t *testing.T) {
	fastAsk(t)
	sim := newSim(simQ{"Which one?", false, []string{"Yes", "Yes", "No"}})
	st := New(Config{Tmux: sim, Pub: &fakePub{}})
	err := st.AnswerAsk(context.Background(), sess, []AskAnswer{{Prompt: "Which one?", Labels: []string{"Yes"}}})
	if err == nil || len(sim.sent) != 0 {
		t.Fatalf("err %v, sent %q", err, sim.sent)
	}
}

// The answer says which by its place: that one's key is typed.
func TestAnAskAnswerTypesThePickOfTwoAlike(t *testing.T) {
	fastAsk(t)
	sim := newSim(simQ{"Which one?", false, []string{"Yes", "Yes", "No"}})
	st := New(Config{Tmux: sim, Pub: &fakePub{}})
	if err := st.AnswerAsk(context.Background(), sess, []AskAnswer{{Prompt: "Which one?", Labels: []string{"Yes"}, Picks: []int{2}}}); err != nil {
		t.Fatal(err)
	}
	if len(sim.sent) != 1 || sim.sent[0][len(sim.sent[0])-1] != "2" {
		t.Fatalf("sent %q", sim.sent)
	}
}

// The person picked the second of [Yes, Yes, No]; the dialog now shows
// [Yes, No]: the list changed, and nothing is typed, whether the answer
// carries the list or only the place.
func TestAnAskAnswerToAChangedListTypesNothing(t *testing.T) {
	fastAsk(t)
	for _, a := range []AskAnswer{
		{Prompt: "Which one?", Labels: []string{"Yes"}, Picks: []int{2}},
		{Prompt: "Which one?", Labels: []string{"Yes"}, Choices: []string{"Yes", "Yes", "No"}, Picks: []int{2}},
		{Prompt: "Which one?", Labels: []string{"No"}, Choices: []string{"Yes", "Yes", "No"}, Picks: []int{3}},
	} {
		sim := newSim(simQ{"Which one?", false, []string{"Yes", "No"}})
		st := New(Config{Tmux: sim, Pub: &fakePub{}})
		if err := st.AnswerAsk(context.Background(), sess, []AskAnswer{a}); err == nil || len(sim.sent) != 0 {
			t.Fatalf("%+v: err %v, sent %q", a, err, sim.sent)
		}
	}
}
