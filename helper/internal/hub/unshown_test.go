package hub

import (
	"testing"

	"github.com/gettogo/togo/helper/internal/wire"
)

// The list a phone gets as it connects has no approving choice either.
func TestTheSnapshotWithholdsWhatIsNotShown(t *testing.T) {
	h := &Hub{approvals: map[string]wire.Approval{}}
	h.trackLocked(wire.Event{Payload: wire.ApprovalOpenEvent{Approval: wire.Approval{RequestID: "r_aaaaaaaaaa", Unshown: true,
		Options: []wire.Option{{N: 1, Label: "Approve", Role: wire.RoleApprove}, {N: 2, Label: "Reject", Role: wire.RoleDeny}}}}})
	if a := h.pendingLocked(); len(a) != 1 || len(a[0].Options) != 1 || a[0].Options[0].N != 2 {
		t.Fatalf("listed %+v", a)
	}
}
