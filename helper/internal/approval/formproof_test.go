package approval

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/gettogo/togo/helper/internal/tmux"
)

func platformForm() (*formSim, []AskAnswer) {
	sim := &formSim{fields: []*simField{
		{prompt: "Which platforms?", kind: "checkbox", opts: []string{"iOS", "macOS", "Linux"}, checked: map[int]bool{1: true}},
		{prompt: "Region", kind: "select", opts: []string{"Europe", "Asia"}, checked: map[int]bool{}},
		{prompt: "Notes", kind: "text"},
		{prompt: "Stage", kind: "select", opts: []string{"Beta", "Final"}, checked: map[int]bool{}},
	}}
	return sim, []AskAnswer{
		{Form: true, Other: true, Prompt: "Which platforms?", Multi: true, Labels: []string{"iOS", "Linux"}, Choices: []string{"iOS", "macOS", "Linux"}},
		{Dropdown: true, Prompt: "Region", Labels: []string{"Asia"}, Choices: []string{"Europe", "Asia"}},
		{Prompt: "Notes", Keep: true},
		{Dropdown: true, Prompt: "Stage", Keep: true, Default: []string{"Beta"}, Choices: []string{"Beta", "Final"}},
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
		"a box more":                          func(s *formSim) { s.fields[0].checked[1] = true },
		"a box less":                          func(s *formSim) { s.fields[0].checked[2] = false },
		"another option":                      func(s *formSim) { s.fields[1].checked = map[int]bool{0: true} },
		"words in Other":                      func(s *formSim) { s.fields[0].other = "watchOS" },
		"other options in a field left alone": func(s *formSim) { s.fields[3].opts = []string{"Dev", "Prod"} },
		"a longer question":                   func(s *formSim) { s.fields[1].prompt = "Region to delete" },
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
				// The last two are left as they are, so Submit is reached once, after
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
	pick := AskAnswer{Form: true, Other: true, Prompt: "Which?", Labels: long[1:2], Choices: long, Picks: []int{2}}
	unsaid := AskAnswer{Form: true, Other: true, Prompt: "Which?", Labels: long[2:]}
	for name, c := range map[string]struct {
		answers []AskAnswer
		want    string
	}{
		"folds like another":      {[]AskAnswer{pick}, formAlike},
		"choices not known":       {[]AskAnswer{unsaid}, otherDialog},
		"a question not answered": {[]AskAnswer{{Form: true, Other: true, Prompt: "Which?", Labels: long[2:], Choices: long}, {Prompt: "Which size?", Keep: true}}, otherDialog},
	} {
		sim := &formSim{fields: []*simField{{prompt: "Which?", kind: "radio", opts: long, checked: map[int]bool{}}}}
		err := New(Config{Tmux: sim, Pub: &fakePub{}}).AnswerChoice(context.Background(), sess, c.answers)
		ae := answerErr(t, err)
		if len(sim.sent) != 0 || !strings.Contains(ae.Msg, c.want) && name != "a question not answered" {
			t.Errorf("%s: %q, keys %v", name, ae.Msg, sim.sent)
		}
	}
}

// The question is a form in the record, and a list that reads the same is
// on the screen, or the other way round: the record says which it is.
func TestTheRecordSaysWhetherItIsAForm(t *testing.T) {
	fastAsk(t)
	labels := []string{"Yes", "No"}
	list := newChoiceSim(simQ{"Delete the build folder?", false, labels})
	form := &formSim{fields: []*simField{{prompt: "Delete the build folder?", kind: "radio", opts: labels, checked: map[int]bool{}}}}
	answer := AskAnswer{Above: "The build folder holds 3 GB.", Form: true, Other: true, Prompt: "Delete the build folder?", Labels: labels[:1], Choices: labels, Picks: []int{1}}
	if err := New(Config{Tmux: list, Pub: &fakePub{}}).AnswerChoice(context.Background(), sess, []AskAnswer{answer}); err == nil || len(list.sent) != 0 {
		t.Errorf("a list for a form: %v, keys %v", err, list.sent)
	}
	answer.Above, answer.Form = "", false
	if err := New(Config{Tmux: form, Pub: &fakePub{}}).AnswerChoice(context.Background(), sess, []AskAnswer{answer}); err == nil || len(form.sent) != 0 {
		t.Errorf("a form for a list: %v, keys %v", err, form.sent)
	}
}

// Boxes too many for one folded line hide words typed into Other: no key.
func TestBoxesThatCouldHideOtherWordsGetNoKey(t *testing.T) {
	fastAsk(t)
	labels := []string{"Build folder part 01", "Build folder part 02", "Build folder part 03"}
	sim := &formSim{fields: []*simField{{prompt: "Which parts?", kind: "checkbox", opts: labels, checked: map[int]bool{}}}}
	err := New(Config{Tmux: sim, Pub: &fakePub{}}).AnswerChoice(context.Background(), sess,
		[]AskAnswer{{Form: true, Other: true, Prompt: "Which parts?", Multi: true, Labels: labels[:1], Choices: labels, Picks: []int{1}}})
	if ae := answerErr(t, err); ae.Msg != formAlike || len(sim.sent) != 0 {
		t.Errorf("%q, keys %v", ae.Msg, sim.sent)
	}
}

// scriptPane shows one screen after another, a key apart.
type scriptPane struct {
	screens []string
	keys    []string
}

func (p *scriptPane) ListSessions(context.Context) ([]tmux.SessionInfo, error) { return nil, nil }
func (p *scriptPane) PasteText(context.Context, string, string) error          { return nil }
func (p *scriptPane) CapturePane(context.Context, string) (string, error) {
	return p.screens[min(len(p.keys), len(p.screens)-1)], nil
}
func (p *scriptPane) SendKeys(_ context.Context, _ string, _ bool, keys ...string) error {
	p.keys = append(p.keys, keys...)
	return nil
}

// formScreen is a recorded form with texts put for others, in pairs.
func formScreen(t *testing.T, name string, pairs ...string) string {
	t.Helper()
	b, err := os.ReadFile("../detect/testdata/omp/v19/" + name + ".txt")
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	for i := 0; i < len(pairs); i += 2 {
		if strings.Count(s, pairs[i]) != 1 {
			t.Fatalf("%q is not once on %s", pairs[i], name)
		}
		s = strings.Replace(s, pairs[i], pairs[i+1], 1)
	}
	return s
}

// A list whose own last choice is Other becomes a dropdown of the same
// question and choices right after Space: no further key, and no panic.
func TestAGroupThatBecomesADropdownStopsTheAnswer(t *testing.T) {
	fastAsk(t)
	own := "│   ○ Other: type your own" + strings.Repeat(" ", 73) + "│\n"
	pane := &scriptPane{screens: []string{
		formScreen(t, "flag-back", own, "", "○ Yes ", "○ Blue", "○ No   ", "○ Other"),
		formScreen(t, "ask-select-open", "Region                  ", "Delete the build folder?", "‹ Europe ›  1/2", "‹ Blue ›  1/2  "),
	}}
	labels := []string{"Blue", "Other"}
	err := New(Config{Tmux: pane, Pub: &fakePub{}}).AnswerChoice(context.Background(), sess,
		[]AskAnswer{{Form: true, Prompt: "Delete the build folder?", Labels: labels[:1], Choices: labels, Picks: []int{1}}})
	if answerErr(t, err); len(pane.keys) != 1 || pane.keys[0] != "Space" {
		t.Fatalf("%v, keys %q", err, pane.keys)
	}
}

// stagingForm asks for a choice longer than the 20 cells it folds to, and
// calls change once, as the last Tab reaches Submit.
func stagingForm(change func(*formSim)) (*formSim, []AskAnswer) {
	sim, answers := platformForm()
	sim.fields[1].opts[1] = "Deploy application staging"
	answers[1].Labels, answers[1].Choices = []string{"Deploy application staging"}, []string{"Europe", "Deploy application staging"}
	done := false
	sim.onKey = func() {
		sim.mu.Lock()
		defer sim.mu.Unlock()
		if !done && !sim.closed && sim.stops()[sim.focus].f < 0 {
			done = true
			change(sim)
		}
	}
	return sim, answers
}

// A pick longer than its fold is answered: it was whole and ticked when
// its question was left. On Submit its first cells must still be there.
func TestAPickLongerThanItsFoldIsSubmitted(t *testing.T) {
	fastAsk(t)
	sim, answers := stagingForm(func(*formSim) {})
	if err := New(Config{Tmux: sim, Pub: &fakePub{}}).AnswerChoice(context.Background(), sess, answers); err != nil || !sim.closed {
		t.Fatalf("%v, closed %v", err, sim.closed)
	}
	sim, answers = stagingForm(func(s *formSim) { s.fields[1].opts[1] = "Delete application staging" })
	err := New(Config{Tmux: sim, Pub: &fakePub{}}).AnswerChoice(context.Background(), sess, answers)
	if answerErr(t, err); sim.closed {
		t.Fatal("submitted with other words in the fold")
	}
}

// The limit of what the screen can prove: on the last Tab the pick becomes
// one with the same first cells, and the agent's record does not say so.
// The two folds are the same, so the answer goes. When the record does
// change, the question is no longer the one answered, and it does not.
func TestAPickReplacedPastItsFold(t *testing.T) {
	fastAsk(t)
	revised := false
	replace := func(s *formSim) { s.fields[1].opts[1], revised = "Deploy application production", true }
	sim, answers := stagingForm(replace)
	if err := New(Config{Tmux: sim, Pub: &fakePub{}}).AnswerChoice(context.Background(), sess, answers); err != nil || !revised || !sim.closed {
		t.Fatalf("the record unchanged: %v, replaced %v, closed %v", err, revised, sim.closed)
	}
	revised = false
	sim, answers = stagingForm(replace)
	ctx := WithStillOpen(context.Background(), func() bool {
		sim.mu.Lock()
		defer sim.mu.Unlock()
		return !revised
	})
	err := New(Config{Tmux: sim, Pub: &fakePub{}}).AnswerChoice(ctx, sess, answers)
	if ae := answerErr(t, err); ae.Msg != notOpen || !revised || sim.closed {
		t.Fatalf("the record changed: %q, replaced %v, closed %v", ae.Msg, revised, sim.closed)
	}
}

// tickedAtDesk moves the tick to another choice once the driver has read
// its own, with the cursor where it was.
type tickedAtDesk struct {
	*formSim
	moved bool
}

func (p *tickedAtDesk) CapturePane(ctx context.Context, tgt string) (string, error) {
	screen, err := p.formSim.CapturePane(ctx, tgt)
	if !p.moved && strings.Contains(screen, "❯ ◉ Blue") {
		p.moved = true
		p.mu.Lock()
		p.fields[0].checked = map[int]bool{0: true}
		p.mu.Unlock()
	}
	return screen, err
}

// The question is left only while it shows the pick: Space is the last key.
func TestAQuestionIsNotLeftWithAnotherTick(t *testing.T) {
	fastAsk(t)
	sim := &tickedAtDesk{formSim: colorFormKept()}
	err := New(Config{Tmux: sim, Pub: &fakePub{}}).AnswerChoice(context.Background(), sess, []AskAnswer{colorPick("Blue"), {Form: true, Prompt: "Button text", Keep: true}})
	if answerErr(t, err); !sim.moved || sim.closed || len(sim.sent) != 3 || sim.sent[2][1] != "Space" {
		t.Fatalf("%v, keys %v", err, sim.sent)
	}
}
