package approval

import (
	"context"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/gettogo/togo/helper/internal/panelock"
)

// noComposerKeys fails when a key went to omp's composer: after Escape,
// Ctrl+C or Tab on Submit, or after the dialog closed.
func noComposerKeys(t *testing.T, sim *formSim) {
	t.Helper()
	if sim.released || sim.afterShut != 0 || sim.composer != "" {
		t.Fatalf("keys reached the composer: released %v, after close %d, %q (keys %v)", sim.released, sim.afterShut, sim.composer, sim.sent)
	}
	for _, k := range sim.sent {
		if slices.Contains(k, "Escape") || slices.Contains(k, "C-c") {
			t.Fatalf("sent %v", sim.sent)
		}
	}
}

func answerErr(t *testing.T, err error) *AskError {
	t.Helper()
	var ae *AskError
	if !asAskError(err, &ae) {
		t.Fatalf("err = %v, want an AskError", err)
	}
	return ae
}

// Words go into no form from away: a field left as it is cannot be read
// back as unchanged, so nothing of an answer with words is typed.
func TestAnswerFormDrivesEveryFieldReadsItBackAndSubmits(t *testing.T) {
	fastAsk(t)
	sim := colorForm()
	st := New(Config{Tmux: sim, Pub: &fakePub{}})
	err := st.AnswerChoice(context.Background(), sess, []AskAnswer{
		{Prompt: "Which color should the button be?", Labels: []string{"Green"}},
		{Prompt: "Button text", Text: "Ship it"},
	})
	if ae := answerErr(t, err); ae.Msg != textNotRecorded || len(sim.sent) != 0 || sim.closed {
		t.Fatalf("err %v, keys %v", err, sim.sent)
	}
}

func TestAnswerFormCheckBoxesDropdownOtherAndSkippedField(t *testing.T) {
	fastAsk(t)
	sim := &formSim{fields: []*simField{
		{prompt: "Which platforms?", kind: "checkbox", opts: []string{"iOS", "macOS", "Linux"}, checked: map[int]bool{0: true}},
		{prompt: "Which database?", kind: "radio", opts: []string{"Postgres", "SQLite"}, checked: map[int]bool{0: true}},
	}}
	st := New(Config{Tmux: sim, Pub: &fakePub{}})
	err := st.AnswerChoice(context.Background(), sess, []AskAnswer{
		{Prompt: "Which platforms?", Multi: true, Labels: []string{"Linux"}, Text: "watchOS"},
		{Prompt: "Which database?", Text: "CockroachDB, 3 nodes"},
	})
	if ae := answerErr(t, err); ae.Msg != textNotRecorded || len(sim.sent) != 0 || sim.closed {
		t.Fatalf("err %v, keys %v", err, sim.sent)
	}
}

func TestAnswerFormRefusesBeforeAnyKey(t *testing.T) {
	fastAsk(t)
	for _, c := range []struct {
		name    string
		answers []AskAnswer
	}{
		{"line break", []AskAnswer{{Prompt: "Button text", Text: "two\nlines"}}},
		{"tab", []AskAnswer{{Prompt: "Button text", Text: "a\tb"}}},
		{"edge space", []AskAnswer{{Prompt: "Button text", Text: "trailing "}}},
		// Longer than its row: the input would show only its end.
		{"too long to read back", []AskAnswer{{Prompt: "Button text", Text: strings.Repeat("x", 80)}}},
		{"another question", []AskAnswer{{Prompt: "Which size?", Labels: []string{"L"}}}},
	} {
		sim := colorForm()
		st := New(Config{Tmux: sim, Pub: &fakePub{}})
		err := st.AnswerChoice(context.Background(), sess, c.answers)
		if answerErr(t, err); len(sim.sent) != 0 {
			t.Errorf("%s: keys %v", c.name, sim.sent)
		}
	}
	sim := colorForm()
	st := New(Config{Tmux: sim, Pub: &fakePub{}})
	err := st.AnswerChoice(context.Background(), sess, []AskAnswer{{Prompt: "Which color should the button be?", Labels: []string{"Purple"}}})
	if ae := answerErr(t, err); !strings.Contains(ae.Msg, "does not offer") || len(sim.sent) != 0 {
		t.Errorf("an option it lacks: err %v, keys %v", err, sim.sent)
	}
}

func TestAnswerFormTypesUnlessTheFieldHoldsExactlyTheAnswer(t *testing.T) {
	fastAsk(t)
	sim := &formSim{fields: []*simField{
		{prompt: "Version", kind: "text", value: "v1.2beta"},
		{prompt: "Tag", kind: "text", placeholder: "latest"},
	}}
	st := New(Config{Tmux: sim, Pub: &fakePub{}})
	err := st.AnswerChoice(context.Background(), sess, []AskAnswer{{Prompt: "Version", Text: "v1.2 beta"}, {Prompt: "Tag", Text: "latest"}})
	if ae := answerErr(t, err); ae.Msg != textNotRecorded || len(sim.sent) != 0 || sim.closed {
		t.Fatalf("err %v, keys %v", err, sim.sent)
	}
}

// Item 2: words typed into a check-box group's Other at the desk count as
// an answer: they are emptied. A radio's pick that Enter on Other did not
// drop is caught by the read-back and nothing is submitted.
func TestAnswerFormClearsOtherAndReadsBackTheRadio(t *testing.T) {
	fastAsk(t)
	sim := &formSim{fields: []*simField{
		{prompt: "Which platforms?", kind: "checkbox", opts: []string{"iOS", "macOS"}, checked: map[int]bool{}, other: "desk words"},
	}}
	st := New(Config{Tmux: sim, Pub: &fakePub{}})
	if err := st.AnswerChoice(context.Background(), sess, []AskAnswer{{Prompt: "Which platforms?", Multi: true, Labels: []string{"iOS"}}}); err != nil {
		t.Fatalf("%v (keys %v)", err, sim.sent)
	}
	if sim.fields[0].other != "" || !sim.fields[0].checked[0] || !sim.closed {
		t.Fatalf("%+v", sim.fields[0])
	}
	noComposerKeys(t, sim)
}

func TestAnswerFormRemovesTypingThatDidNotShow(t *testing.T) {
	fastAsk(t)
	sim := colorForm()
	st := New(Config{Tmux: sim, Pub: &fakePub{}})
	err := st.AnswerChoice(context.Background(), sess, []AskAnswer{
		{Prompt: "Which color should the button be?", Labels: []string{"Red"}},
		{Prompt: "Button text", Text: "Go"},
	})
	if ae := answerErr(t, err); ae.Msg != textNotRecorded || len(sim.sent) != 0 || sim.closed {
		t.Fatalf("err %v, keys %v", err, sim.sent)
	}
}

// Items 3 and 4: the dialog closed at the desk in the middle of the
// answer. No key may follow it: they would go into omp's composer.
func TestAnswerFormSendsNothingOnceTheDialogCloses(t *testing.T) {
	fastAsk(t)
	for n := 1; n <= 4; n++ {
		sim := colorFormKept()
		sim.closeAt = n
		st := New(Config{Tmux: sim, Pub: &fakePub{}})
		err := st.AnswerChoice(context.Background(), sess, []AskAnswer{
			{Prompt: "Which color should the button be?", Labels: []string{"Blue"}},
			{Prompt: "Button text", Keep: true},
		})
		answerErr(t, err)
		noComposerKeys(t, sim)
	}
}

// Item 5: a required field left empty sends the focus back with omp's
// message; that is a failure that says so.
func TestAnswerFormSaysWhenOmpKeepsTheFormOpen(t *testing.T) {
	fastAsk(t)
	sim := colorForm()
	st := New(Config{Tmux: sim, Pub: &fakePub{}})
	err := st.AnswerChoice(context.Background(), sess, []AskAnswer{{Prompt: "Which color should the button be?", Labels: []string{"Blue"}}})
	if ae := answerErr(t, err); !strings.Contains(ae.Msg, "Required") || sim.closed {
		t.Fatalf("err %v closed %v", err, sim.closed)
	}
	noComposerKeys(t, sim)
}

// Item 5: the dialog left the screen, but the agent's record of the
// answer never came: not confirmed. Once it comes, taken.
func TestAnswerFormWaitsForTheRecord(t *testing.T) {
	fastAsk(t)
	sim := colorFormKept()
	st := New(Config{Tmux: sim, Pub: &fakePub{}})
	answers := []AskAnswer{{Prompt: "Which color should the button be?", Labels: []string{"Red"}}, {Prompt: "Button text", Keep: true}}
	checks := 0
	err := st.AnswerChoiceOpen(context.Background(), sess, answers, func() bool { checks++; return true })
	if ae := answerErr(t, err); !strings.Contains(ae.Msg, "not recorded") || !sim.closed {
		t.Fatalf("err %v", err)
	}
	sim = colorFormKept()
	st = New(Config{Tmux: sim, Pub: &fakePub{}})
	checks = 0
	if err := st.AnswerChoiceOpen(context.Background(), sess, answers, func() bool { checks++; return checks < 3 }); err != nil {
		t.Fatalf("err %v", err)
	}
}

// A second device's answer that waited for the pane finds the question
// answered and types nothing.
func TestAnswerFormChecksTheQuestionIsStillOpen(t *testing.T) {
	fastAsk(t)
	sim := colorForm()
	st := New(Config{Tmux: sim, Pub: &fakePub{}})
	err := st.AnswerChoiceOpen(context.Background(), sess, []AskAnswer{{Prompt: "Which color should the button be?", Labels: []string{"Red"}}}, func() bool { return false })
	if ae := answerErr(t, err); !strings.Contains(ae.Msg, "already answered") || len(sim.sent) != 0 {
		t.Fatalf("err %v keys %v", err, sim.sent)
	}
}

// The person at the desk moved to Submit first: the driver goes back.
func TestAnswerFormGoesBackToAnEarlierField(t *testing.T) {
	fastAsk(t)
	sim := colorFormKept()
	sim.focus = len(sim.stops()) - 1
	sim.fields[1].value = "old words"
	st := New(Config{Tmux: sim, Pub: &fakePub{}})
	err := st.AnswerChoice(context.Background(), sess, []AskAnswer{
		{Prompt: "Which color should the button be?", Labels: []string{"Red"}},
		{Prompt: "Button text", Keep: true},
	})
	if err != nil || !sim.closed || sim.fields[1].value != "old words" {
		t.Fatalf("err %v closed %v value %q keys %v", err, sim.closed, sim.fields[1].value, sim.sent)
	}
	noComposerKeys(t, sim)
}

// Only the form leaves a question as it is.
func TestAnswerChoiceRefusesAKeptQuestion(t *testing.T) {
	fastAsk(t)
	sim := newChoiceSim(simQ{"Which color?", false, []string{"Red", "Blue"}})
	st := New(Config{Tmux: sim, Pub: &fakePub{}})
	err := st.AnswerChoice(context.Background(), sess, []AskAnswer{{Prompt: "Which color?", Keep: true}})
	if answerErr(t, err); len(sim.sent) != 0 {
		t.Fatalf("keys %v", sim.sent)
	}
}

// A prompt sent while the form is being answered waits for the pane's one
// lock: its keys come after the whole answer, never between its keys.
func TestAnswerFormAndAPromptDoNotInterleave(t *testing.T) {
	fastAsk(t)
	sim := colorFormKept()
	var once sync.Once
	prompted := make(chan struct{})
	sim.onKey = func() {
		once.Do(func() {
			go func() {
				defer close(prompted)
				mu := panelock.For(sess) // what session.SendText takes
				mu.Lock()
				defer mu.Unlock()
				_ = sim.SendKeys(context.Background(), "", true, "PROMPT")
			}()
		})
	}
	st := New(Config{Tmux: sim, Pub: &fakePub{}})
	err := st.AnswerChoice(context.Background(), sess, []AskAnswer{
		{Prompt: "Which color should the button be?", Labels: []string{"Red"}}, {Prompt: "Button text", Keep: true},
	})
	<-prompted
	if err != nil {
		t.Fatal(err)
	}
	last := len(sim.sent) - 1
	if !reflect.DeepEqual(sim.sent[last], []string{"true", "PROMPT"}) || !reflect.DeepEqual(sim.sent[last-1], []string{"false", "Enter"}) {
		t.Fatalf("keys %v: the prompt came in the middle of the answer", sim.sent)
	}
}

// A stop sent while the form is being answered goes past the pane lock;
// the answer then sends no further key.
func TestAnswerFormSendsNothingAfterAStop(t *testing.T) {
	fastAsk(t)
	sim := colorForm()
	var once sync.Once
	stopAt := -1
	sim.onKey = func() {
		once.Do(func() {
			// What the engine's StopKeys does: no lock, the generation on.
			panelock.Stop(sess)
			sim.mu.Lock()
			stopAt = len(sim.sent)
			sim.mu.Unlock()
		})
	}
	st := New(Config{Tmux: sim, Pub: &fakePub{}})
	err := st.AnswerChoice(context.Background(), sess, []AskAnswer{
		{Prompt: "Which color should the button be?", Labels: []string{"Blue"}}, {Prompt: "Button text", Keep: true},
	})
	if ae := answerErr(t, err); !strings.Contains(ae.Msg, "stop") || len(sim.sent) != stopAt || sim.closed {
		t.Fatalf("err %v, keys %v after the stop at %d", err, sim.sent, stopAt)
	}
}
