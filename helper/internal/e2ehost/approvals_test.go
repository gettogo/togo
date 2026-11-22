package e2ehost

import (
	"encoding/json"
	"testing"
	"time"
)

type listedApproval struct {
	ID        string    `json:"id"`
	Session   string    `json:"session"`
	ExpiresAt time.Time `json:"expiresAt"`
}

func listApprovals(t *testing.T, h *Host) []listedApproval {
	t.Helper()
	var got []listedApproval
	if err := json.Unmarshal(h.api(t, "GET", "/approvals", "")["approvals"], &got); err != nil {
		t.Fatal(err)
	}
	return got
}

// With a short approval lifetime an open question stays listed and
// answerable past two lifetimes, because the helper renews it while the agent
// waits, and /approvals shows the expiry moving.
func TestShortApprovalLifetimeIsRenewedWhileOpen(t *testing.T) {
	const ttl = 2 * time.Second
	h, id := startOpenCodeHostOpts(t, Options{ApprovalTTL: ttl})
	c := appConnection(t, h)
	chat(t, c, id)
	send(c, id, "ASK Which color?")
	p := waitPending(t, c, id)

	var first listedApproval
	waitUntil(t, "the approval is listed by the control endpoint", func() bool {
		if l := listApprovals(t, h); len(l) == 1 {
			first = l[0]
			return true
		}
		return false
	})
	if first.ID != p.RequestID || first.Session != id {
		t.Fatalf("listed %+v, want request %s in session %s", first, p.RequestID, id)
	}
	if left := time.Until(first.ExpiresAt); left <= 0 || left > ttl+time.Second {
		t.Fatalf("expiry is %v from now, want within the %v lifetime", left, ttl)
	}

	waitUntil(t, "two lifetimes have passed", func() bool { return time.Since(first.ExpiresAt) > ttl })
	l := listApprovals(t, h)
	if len(l) != 1 || l[0].ID != first.ID {
		t.Fatalf("after two lifetimes the list is %+v, want %s still open", l, first.ID)
	}
	if !l[0].ExpiresAt.After(first.ExpiresAt) {
		t.Errorf("expiry did not move: %v then %v", first.ExpiresAt, l[0].ExpiresAt)
	}
	answerTo(c, p.RequestID, "option:2")
	waitUntil(t, "the reply names the answer", func() bool { return holds(chat(t, c, id), "assistant", "Answered: Blue") != nil })
}

func TestApprovalsRouteListsNothingWhenNothingIsOpen(t *testing.T) {
	h, _ := startHost(t)
	if l := listApprovals(t, h); len(l) != 0 {
		t.Errorf("approvals = %+v", l)
	}
}
