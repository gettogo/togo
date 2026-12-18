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
// reconcile saw it go: start 2 begins, which ends start 1 without a
// removal on the wire. Start 2 is published and then dies before any
// listing saw it, or lives. It is announced removed exactly once if it
// dies, never if it lives.
func TestARestoredSessionThatDiesUnseenIsRemoved(t *testing.T) {
	ctx := context.Background()
	for name, lives := range map[string]bool{"dies": false, "lives": true} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			h.list(session.Session{ID: sid, Managed: true, Run: 1})
			h.w.Reconcile(ctx)
			h.list()
			h.w.starts.Begin(sid, 2)
			h.w.starts.Confirm(sid, 2)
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
	h.w.starts.Begin(sid, 1)
	h.w.starts.Confirm(sid, 1)
	h.w.Reconcile(ctx)
	h.w.Reconcile(ctx)
	if got := h.removals(); !slices.Equal(got, []int{1}) {
		t.Fatalf("removals %v, want [1]", got)
	}
}

// Start 2 begins; a scan taken while it is provisioned is empty and ends
// nothing. Once published, the next empty scan ends it, exactly once.
func TestAStartBeingProvisionedOutlivesAnEmptyScan(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	h.list(session.Session{ID: sid, Managed: true, Run: 1})
	h.w.Reconcile(ctx)
	h.list()
	h.w.starts.Begin(sid, 2)
	h.w.Reconcile(ctx)
	if got := h.removals(); len(got) != 0 {
		t.Fatalf("removals %v during provisioning, want none", got)
	}
	h.w.starts.Observe(sid, 2) // published
	h.w.starts.Shown(sid, 2)
	h.w.Reconcile(ctx)
	h.w.Reconcile(ctx)
	if got := h.removals(); !slices.Equal(got, []int{2}) {
		t.Fatalf("removals %v, want [2]", got)
	}
}

// A reconcile listed before the restore and finishes after it: its
// empty listing cannot end start 2, which a later listing finds alive.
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
	h.w.starts.Begin(sid, 2)
	h.w.starts.Confirm(sid, 2)
	time.Sleep(10 * time.Millisecond)
	close(release)
	<-done
	h.w.list = func(context.Context) ([]session.Session, error) {
		return []session.Session{{ID: sid, Managed: true, Run: 2}}, nil
	}
	h.w.Reconcile(ctx)
	if got := h.removals(); len(got) != 0 {
		t.Fatalf("removals %v, want none: start 1 ended with the restore, start 2 lives", got)
	}
}
