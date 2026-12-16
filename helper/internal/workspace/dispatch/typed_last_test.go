package dispatch

import (
	"context"
	"runtime"
	"strings"
	"testing"

	"github.com/gettogo/togo/helper/internal/approval"
	"github.com/gettogo/togo/helper/internal/wire"
)

// After the last look the answer's own capture comes before the first
// key: another command on screen only then gets nothing.
func TestARequestChangedBetweenTheLookAndTheFirstKey(t *testing.T) {
	r := newTypedRig(t, 0)
	screen := r.pane.screen
	once := false
	r.pane.look = func() {
		if !once {
			once = true
			r.pane.show(strings.ReplaceAll(screen, "touch a.txt", "rm -rf ~/work"))
		}
	}
	wantState(t, r.answer(t, "k1", "1"), "accepted", "")
	wantState(t, r.receipt(t, "k1"), "withdrawn", approval.TypedPromptGone)
	wantTyped(t, r.pane.keys())
}

// ompMoved is OMP's dialog with the cursor on its second choice.
func ompMoved(t *testing.T, screen string) string {
	moved := strings.Replace(strings.Replace(screen, "│ ❯ Approve   ", "│   Approve   ", 1), "│   Approve bash", "│ ❯ Approve bash", 1)
	if moved == screen {
		t.Fatal("the recorded screen changed")
	}
	return moved
}

// Between the arrow and the confirm key the dialog asks about another
// command, or the request is answered at the desk: no confirm goes, and
// the answer is in doubt, never "not sent" and never typed again.
func TestARequestChangedBetweenTwoKeys(t *testing.T) {
	screen := ompDialog(t, "o5")
	for _, change := range []string{"screen", "desk"} {
		r := newTypedRigAs(t, "omp", 0, screen, func(*approval.Store) {})
		moved := ompMoved(t, screen)
		r.pane.react = func(k []string) string {
			if change == "desk" {
				r.apr.CloseDesk(r.native)
				return moved
			}
			return strings.Replace(moved, "echo  a   b", "echo  a   c", 1)
		}
		r.answer(t, "k1", "2")
		wantState(t, r.receipt(t, "k1"), "uncertain", "delivery_unknown")
		wantTyped(t, r.pane.keys(), "Down")
	}
}

// Two devices: the workspace and another workspace client race; one key
// goes. A phone answer right after keys left in doubt is held back too.
func TestTwoDevicesTypeOneAnswer(t *testing.T) {
	r := newTypedRig(t, 0)
	inside, release := make(chan struct{}), make(chan struct{})
	r.svc.beforeCall = func() {
		close(inside)
		<-release
	}
	first := make(chan string, 1)
	go func() { first <- r.answer(t, "k1", "1").State }()
	<-inside
	second := r.answer(t, "k2", "4")
	close(release)
	if <-first != "accepted" || second.State != "refused" {
		t.Fatalf("first %v, second %+v", first, second)
	}
	wantTyped(t, r.pane.keys(), "1")

	// Keys that did not take: the phone's answer waits a moment.
	r = newTypedRig(t, 0)
	dialog := r.pane.screen
	r.pane.react = func([]string) string { return dialog }
	r.answer(t, "k1", "1")
	wantState(t, r.receipt(t, "k1"), "uncertain", "delivery_unknown")
	if err := r.apr.Answer(context.Background(), r.native, "deny", wire.ByPhone); err == nil {
		t.Fatal("the phone typed over keys in doubt")
	}
	wantTyped(t, r.pane.keys(), "1")
}

// The helper dies between the arrow and the confirm key: the answer is
// uncertain after the restart, and nothing is typed again.
func TestAHelperKilledBetweenTheKeys(t *testing.T) {
	screen := ompDialog(t, "o5")
	r := newTypedRigAs(t, "omp", 0, screen, func(*approval.Store) {})
	r.pane.react = func([]string) string { runtime.Goexit(); return "" }
	r.crash(t, "k1", "2")
	wantState(t, r.receipt(t, "k1"), "uncertain", "delivery_unknown")
	wantTyped(t, r.pane.keys(), "Down")
	// The restarted helper's service: a second answer is refused.
	r.svc = Start(t.Context(), r.db, nil, r.roster, quietRoster{r.roster})
	r.svc.SetAnswers(r.apr, &fakeAgent{})
	t.Cleanup(r.svc.Close)
	wantState(t, r.answer(t, "k2", "1"), "refused", "answer_uncertain")
	wantTyped(t, r.pane.keys(), "Down")
}
