package approval

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/gettogo/togo/helper/internal/detect"
)

// pinned answers "Which color?" with Blue under the workspace's check.
func pinned(sim Tmux) error {
	ctx := WithDialog(context.Background(), func(screen string) bool {
		return detect.OMPAsk{Prompt: "Which color?", Labels: []string{"Red", "Blue"},
			Details: []string{"About Red.", "About Blue."}, Pick: 1}.AsksOnly(screen)
	})
	return New(Config{Tmux: sim, Pub: &fakePub{}}).AnswerChoice(ctx, sess, []AskAnswer{{Prompt: "Which color?", Labels: []string{"Blue"}}})
}

func TestAPinnedListIsAnswered(t *testing.T) {
	fastAsk(t)
	sim := newChoiceSim(simQ{"Which color?", false, []string{"Red", "Blue"}})
	if err := pinned(sim); err != nil || !sim.closed || len(sim.sent) != 2 {
		t.Fatalf("%v, keys %v", err, sim.sent)
	}
}

// The first question of a batch reads the same as the question alone.
func TestAPinnedAnswerLeavesABatchAlone(t *testing.T) {
	fastAsk(t)
	sim := newChoiceSim(simQ{"Which color?", false, []string{"Red", "Blue"}}, simQ{"Delete it?", false, []string{"Yes", "No"}})
	var ae *AskError
	if err := pinned(sim); !errors.As(err, &ae) || len(sim.sent) != 0 {
		t.Fatalf("%v, keys %v", err, sim.sent)
	}
}

// movedAtDesk moves the cursor back up once the driver has read it on Blue.
type movedAtDesk struct {
	*choiceSim
	onBlue int
}

func (m *movedAtDesk) CapturePane(ctx context.Context, tgt string) (string, error) {
	screen, err := m.choiceSim.CapturePane(ctx, tgt)
	if strings.Contains(screen, "❯ ○ Blue") {
		if m.onBlue++; m.onBlue == 1 {
			m.mu.Lock()
			m.cursor = 0
			m.mu.Unlock()
		}
	}
	return screen, err
}

// The desk moves the cursor after the look: Enter would take Red.
func TestAPinnedAnswerChecksTheCursorBeforeEnter(t *testing.T) {
	fastAsk(t)
	sim := &movedAtDesk{choiceSim: newChoiceSim(simQ{"Which color?", false, []string{"Red", "Blue"}})}
	var de *DoubtError
	if err := pinned(sim); !errors.As(err, &de) || sim.closed || len(sim.sent) != 1 {
		t.Fatalf("%v, keys %v", err, sim.sent)
	}
}

// The question closes after an answer's first key: no driver types its
// next, whoever answers. The batch still shows the next question.
func TestKeysStopWhenTheQuestionCloses(t *testing.T) {
	fastAsk(t)
	qs := []simQ{{"Which color?", false, []string{"Red", "Blue"}}, {"Which size?", false, []string{"S", "L"}}}
	answers := []AskAnswer{{Prompt: "Which color?", Labels: []string{"Blue"}, Choices: []string{"Red", "Blue"}},
		{Prompt: "Which size?", Labels: []string{"L"}, Choices: []string{"S", "L"}}}
	fields := make([]AskAnswer, len(answers))
	for i, a := range answers {
		a.Form, a.Other = true, true
		fields[i] = a
	}
	list, claude := newChoiceSim(qs...), newSim(qs...)
	form := &formSim{fields: []*simField{{prompt: "Which color?", kind: "radio", opts: []string{"Red", "Blue"}, checked: map[int]bool{}},
		{prompt: "Which size?", kind: "radio", opts: []string{"S", "L"}, checked: map[int]bool{}}}}
	for name, c := range map[string]struct {
		sim  Tmux
		sent func() int
		send func(*Store, context.Context) error
	}{
		"list":   {list, func() int { return len(list.sent) }, func(s *Store, ctx context.Context) error { return s.AnswerChoice(ctx, sess, answers) }},
		"form":   {form, func() int { return len(form.sent) }, func(s *Store, ctx context.Context) error { return s.AnswerChoice(ctx, sess, fields) }},
		"claude": {claude, func() int { return len(claude.sent) }, func(s *Store, ctx context.Context) error { return s.AnswerAsk(ctx, sess, answers) }},
	} {
		ctx := WithStillOpen(context.Background(), func() bool { return c.sent() == 0 })
		var de *DoubtError
		if err := c.send(New(Config{Tmux: c.sim, Pub: &fakePub{}}), ctx); !errors.As(err, &de) || c.sent() != 1 {
			t.Errorf("%s: %v, %d keys", name, err, c.sent())
		}
	}
}
