package watch

import (
	"context"
	"testing"

	"github.com/gettogo/togo/helper/internal/session"
)

// A shown session vanishes, the listing that would notice fails, and the
// person's kill forgets the id: the removal is still owed, and the next
// listing that works sends it, once.
func TestARemovalOwedOutlivesAFailedListingAndAKill(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	h.list(session.Session{ID: sid, Managed: true, Run: 1})
	h.w.Reconcile(ctx)
	h.list()
	list := h.w.list
	h.w.list = func(context.Context) ([]session.Session, error) { return nil, context.Canceled }
	h.w.Reconcile(ctx)
	h.w.starts.Forget(sid)
	h.w.list = list
	h.w.Reconcile(ctx)
	h.w.Reconcile(ctx)
	if len(h.removals()) != 1 {
		t.Fatalf("after successful kill and failed listing, removals=%v", h.removals())
	}
}

// A shown session vanishes and a restore of it fails before any listing:
// the removal of the id is still owed and goes out once.
func TestARemovalOwedOutlivesAFailedRestore(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	h.list(session.Session{ID: sid, Managed: true, Run: 1})
	h.w.Reconcile(ctx)
	h.list()
	h.w.starts.Begin(sid, 2)
	h.w.starts.Failed(sid, 2)
	h.w.Reconcile(ctx)
	h.w.Reconcile(ctx)
	if len(h.removals()) != 1 {
		t.Fatalf("after disappearance of a shown start and a failed restore, removals=%v", h.removals())
	}
}
