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
		return detect.OMPAsksOnly(screen, "Which color?", []string{"Red", "Blue"})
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
