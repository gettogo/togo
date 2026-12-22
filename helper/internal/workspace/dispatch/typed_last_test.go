package dispatch

import (
	"context"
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
