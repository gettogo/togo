package session_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/hub"
	"github.com/gettogo/togo/helper/internal/panelock"
	"github.com/gettogo/togo/helper/internal/session"
	"github.com/gettogo/togo/helper/internal/wire"
)

// A harness relaunch meant for one start, refused because another start
// took its place, leaves that start as it was: the exit it reported while
// the relaunch waited stays, and the caller's mark never runs.
func TestARefusedRelaunchLeavesTheNextStartsExit(t *testing.T) {
	s := replyService(t)
	a, out := teeSession(t, s)
	swap, done := restoreBetween(t, s, a.ID)
	swap()
	b := done()
	waitPane(t, s, b.ID, "tee")
	h := hub.New(s, nil)
	h.SetStatus(b.ID, "working", nil)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, unlock, err := panelock.Acquire(ctx, b.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	marks := 0
	refused := make(chan error, 1)
	go func() {
		refused <- h.RelaunchWith(ctx, a.ID, a.Run, []string{"/usr/bin/tee", out}, func() func() {
			marks++
			return nil
		})
	}()
	for !panelock.Waiting(b.ID) {
		if ctx.Err() != nil {
			t.Fatal("the relaunch never waited for the pane")
		}
		time.Sleep(time.Millisecond)
	}
	h.SetExit(b.ID, wire.StatusFailed, &wire.SessionExit{Reason: wire.ExitReasonUsageLimit})
	unlock()
	if err := <-refused; !errors.Is(err, session.ErrNotFound) {
		t.Fatalf("relaunch of start %d: %v, want ErrNotFound", a.Run, err)
	}
	if status, exit := h.AgentStatus(b.ID); exit == nil || status != wire.StatusFailed {
		t.Fatalf("start %d lost its exit to a relaunch refused for start %d: status %q exit %v", b.Run, a.Run, status, exit)
	}
	if marks != 0 {
		t.Fatalf("the caller's mark ran %d times for a refused start", marks)
	}
}
