package approval

import (
	"context"
	"strings"
	"testing"
)

func platformForm() (*formSim, []AskAnswer) {
	sim := &formSim{fields: []*simField{
		{prompt: "Which platforms?", kind: "checkbox", opts: []string{"iOS", "macOS", "Linux"}, checked: map[int]bool{1: true}},
		{prompt: "Region", kind: "select", opts: []string{"Europe", "Asia"}, checked: map[int]bool{}},
		{prompt: "Notes", kind: "text"},
	}}
	return sim, []AskAnswer{
		{Prompt: "Which platforms?", Multi: true, Labels: []string{"iOS", "Linux"}, Choices: []string{"iOS", "macOS", "Linux"}},
		{Prompt: "Region", Labels: []string{"Asia"}, Choices: []string{"Europe", "Asia"}},
		{Prompt: "Notes", Keep: true},
	}
}

// A form of boxes, a dropdown and a field left alone is still answered.
func TestAFormOfSeveralFieldsIsProvedAndSubmitted(t *testing.T) {
	fastAsk(t)
	sim, answers := platformForm()
	err := New(Config{Tmux: sim, Pub: &fakePub{}}).AnswerChoice(context.Background(), sess, answers)
	if err != nil || !sim.closed || sim.fields[0].checked[1] || !sim.fields[0].checked[2] || !sim.fields[1].checked[1] {
		t.Fatalf("%v, closed %v, %+v", err, sim.closed, sim.fields[0])
	}
	noComposerKeys(t, sim)
}

// The desk changes an answer once the form was read back, as the last Tab
// reaches Submit: that Tab is the last key.
func TestAFormChangedOnSubmitIsNotSubmitted(t *testing.T) {
	fastAsk(t)
	for name, change := range map[string]func(*formSim){
		"a box more":        func(s *formSim) { s.fields[0].checked[1] = true },
		"a box less":        func(s *formSim) { s.fields[0].checked[2] = false },
		"another option":    func(s *formSim) { s.fields[1].checked = map[int]bool{0: true} },
		"words in Other":    func(s *formSim) { s.fields[0].other = "watchOS" },
		"a longer question": func(s *formSim) { s.fields[1].prompt = "Region to delete" },
		"one more question": func(s *formSim) {
			s.fields = append(s.fields, &simField{prompt: "Delete the old ones?", kind: "radio", opts: []string{"Yes", "No"}, checked: map[int]bool{0: true}})
			s.focus = len(s.stops()) - 1
		},
	} {
		sim, answers := platformForm()
		visits, was := 0, false
		sim.onKey = func() {
			sim.mu.Lock()
			defer sim.mu.Unlock()
			on := !sim.closed && sim.stops()[sim.focus].f < 0
			if on && !was {
				// Notes is left as it is, so Submit is reached once, after
				// the whole form was read back from its first field.
				if visits++; visits == 1 {
					change(sim)
				}
			}
			was = on
		}
		err := New(Config{Tmux: sim, Pub: &fakePub{}}).AnswerChoice(context.Background(), sess, answers)
		if answerErr(t, err); sim.closed || visits != 1 {
			t.Errorf("%s: closed %v after %d visits, %v", name, sim.closed, visits, err)
		}
		noComposerKeys(t, sim)
	}
}

// What could not be proved on Submit is refused before any key.
func TestAFormThatCannotBeProvedGetsNoKey(t *testing.T) {
	fastAsk(t)
	long := []string{"Delete the build folder now", "Delete the build folder later", "No"}
	pick := AskAnswer{Prompt: "Which?", Labels: long[1:2], Choices: long, Picks: []int{2}}
	unsaid := AskAnswer{Prompt: "Which?", Labels: long[2:]}
	for name, c := range map[string]struct {
		answers []AskAnswer
		want    string
	}{
		"folds like another":      {[]AskAnswer{pick}, formAlike},
		"choices not known":       {[]AskAnswer{unsaid}, otherDialog},
		"a question not answered": {[]AskAnswer{{Prompt: "Which?", Labels: long[2:], Choices: long}, {Prompt: "Which size?", Keep: true}}, otherDialog},
	} {
		sim := &formSim{fields: []*simField{{prompt: "Which?", kind: "radio", opts: long, checked: map[int]bool{}}}}
		err := New(Config{Tmux: sim, Pub: &fakePub{}}).AnswerChoice(context.Background(), sess, c.answers)
		ae := answerErr(t, err)
		if len(sim.sent) != 0 || !strings.Contains(ae.Msg, c.want) && name != "a question not answered" {
			t.Errorf("%s: %q, keys %v", name, ae.Msg, sim.sent)
		}
	}
}
