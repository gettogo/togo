package watch

import (
	"context"
	"testing"

	"github.com/gettogo/togo/helper/internal/session"
	"github.com/gettogo/togo/helper/internal/wire"
)

// The exit saved with start 1 is not restored once start 2 began and was
// confirmed while the listing that showed start 1 was handled.
func TestAnExitOfAStartThatEndedIsNotRestored(t *testing.T) {
	h := newStartHarness(t)
	s := h.sessions[0]
	s.Run = 1
	s.SavedExit = &session.SavedExit{Status: wire.StatusEnded, Exit: wire.SessionExit{Reason: wire.ExitReasonExit}}
	h.list(s)
	h.w.attach = func(context.Context, string) error {
		h.w.starts.Begin(sid, 2)
		h.w.starts.Confirm(sid, 2)
		return nil
	}
	h.w.Reconcile(context.Background())
	if h.restored != 0 {
		t.Fatal("restored start 1's exit after start 2 was confirmed")
	}
}
