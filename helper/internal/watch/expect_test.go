package watch

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/session"
)

// removals are the starts of sid the harness saw announced as removed.
func (h *harness) removals() []int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.removedRuns)
}

func (h *harness) list(s ...session.Session) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.sessions = s
}

// The tmux server dies and the person restores the session before any
// reconcile saw it go. The restore publishes start 2, which dies before
// any listing saw it: the watcher knew start 1 only, and a removal of
// start 1 is late word once start 2 is known. Start 2 is announced
// removed exactly once; a restored session that lives is never.
func TestARestoredSessionThatDiesUnseenIsRemoved(t *testing.T) {
	ctx := context.Background()
	for name, lives := range map[string]bool{"dies": false, "lives": true} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			h.list(session.Session{ID: sid, Managed: true, Run: 1})
			h.w.Reconcile(ctx)
			known := 1
			h.w.cfg.Later = func(_ string, run int) bool { return run < known }
			h.list()
			h.w.Expect(sid, 2) // the restore, before it publishes start 2
			known = 2
			if lives {
				h.list(session.Session{ID: sid, Managed: true, Run: 2})
			}
			h.w.Reconcile(ctx)
			h.w.Reconcile(ctx)
			want := []int{2}
			if lives {
				want = nil
			}
			if got := h.removals(); !slices.Equal(got, want) {
				t.Fatalf("removals %v, want %v", got, want)
			}
		})
	}
}

// A session just created dies before any listing saw it: it is
// announced removed once.
func TestACreatedSessionThatDiesUnseenIsRemoved(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	h.list()
	h.w.Expect(sid, 1)
	h.w.Reconcile(ctx)
	h.w.Reconcile(ctx)
	if got := h.removals(); !slices.Equal(got, []int{1}) {
		t.Fatalf("removals %v, want [1]", got)
	}
}

// A reconcile that listed before the restore finishes before the restore
// is registered: its empty listing ends start 1 and cannot use up start
// 2, which a later listing finds alive.
func TestAListingFromBeforeARestoreLeavesItsStart(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	h.list(session.Session{ID: sid, Managed: true, Run: 1})
	h.w.Reconcile(ctx)
	inList, release := make(chan struct{}), make(chan struct{})
	h.w.list = func(context.Context) ([]session.Session, error) {
		close(inList)
		<-release
		return nil, nil // taken while the server was down
	}
	done := make(chan struct{})
	go func() { h.w.Reconcile(ctx); close(done) }()
	<-inList
	expected := make(chan struct{})
	go func() { h.w.Expect(sid, 2); close(expected) }()
	select {
	case <-expected:
		t.Fatal("the restore was registered while a listing from before it was in use")
	case <-time.After(50 * time.Millisecond):
	}
	close(release)
	<-done
	<-expected
	h.w.list = func(context.Context) ([]session.Session, error) {
		return []session.Session{{ID: sid, Managed: true, Run: 2}}, nil
	}
	h.w.Reconcile(ctx)
	if got := h.removals(); !slices.Equal(got, []int{1}) {
		t.Fatalf("removals %v, want only start 1's", got)
	}
}
