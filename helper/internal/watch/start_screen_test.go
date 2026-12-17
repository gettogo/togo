package watch

import (
	"context"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/session"
)

// Start 1 left a prompt on screen when its tmux server died. Start 2 of
// the id draws the very same prompt as its first screen (a trust dialog,
// say): it is start 2's prompt, and it is reported.
func TestAnIdenticalFirstScreenOfStartTwoIsReported(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	h.list(session.Session{ID: sid, Managed: true, Run: 1})
	h.w.Reconcile(ctx)
	h.setScreen(promptA)
	h.work(t)
	h.advance(10 * time.Second)
	h.w.Tick(ctx)
	if len(h.seen) != 1 {
		t.Fatalf("start 1's prompt: PromptSeen calls = %d, want 1", len(h.seen))
	}
	beginStart(h, 2)
	h.list(session.Session{ID: sid, Managed: true, Run: 2})
	h.w.Reconcile(ctx)
	h.advance(10 * time.Second)
	h.w.Tick(ctx)
	h.work(t)
	h.advance(10 * time.Second)
	h.w.Tick(ctx)
	if len(h.seen) != 2 {
		t.Fatalf("start 2's first screen: PromptSeen calls = %d, want 2", len(h.seen))
	}
}

// beginStart is a restore starting the id again at run.
func beginStart(h *harness, run int) { h.w.starts.Begin(sid, run) }
