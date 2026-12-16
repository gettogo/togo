package approval

import (
	"strconv"
	"time"

	"github.com/gettogo/togo/helper/internal/wire"
)

// handOverWait is how long a reply waits for the asker to take it. An
// asker that waits takes it at once; one that does not has given up.
var handOverWait = 2 * time.Second

// drained reports whether the asker took the reply left for it, by its
// one-place channel emptying, within handOverWait. The reply is left in
// the channel as version 1 always left it; only the workspace waits.
func drained(queued func() int) bool {
	deadline := time.Now().Add(handOverWait)
	for queued() > 0 {
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(5 * time.Millisecond)
	}
	return true
}

// Ending is how an approval ended: its resolution and, when Togo answered
// it and the answer was typed or taken, the decision (allowed, denied or
// answered) and the choice it sent, as the workspace names its choices.
type Ending struct {
	Resolution, Decision, Choice string
}

// textChoice is the workspace's choice for a typed reply.
const textChoice = "text"

// endedLocked keeps the decision and choice of Togo's own answer to e.
// Callers hold s.mu.
func endedLocked(e *entry, d wire.Decision, opt *wire.Option) {
	decision, choice := "answered", ""
	switch {
	case opt != nil:
		choice = strconv.Itoa(opt.N)
		switch opt.Role {
		case wire.RoleApprove, wire.RoleApproveAlways:
			decision = "allowed"
		case wire.RoleDeny:
			decision = "denied"
		}
	case d.Kind == wire.DecisionDeny:
		// No deny option: Escape declined it.
		decision = "denied"
	case d.Kind == wire.DecisionText:
		choice = textChoice
	}
	e.decision, e.choice = decision, choice
}

// Ended reports how approval requestID ended, while the store keeps it.
// ok is false for one still pending or not known. Decision and Choice are
// set only when the phone's answer closed it and the waiting asker took
// that answer.
func (s *Store) Ended(requestID string) (Ending, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.entries[requestID]
	if !ok || e.state != stateClosed {
		return Ending{}, false
	}
	out := Ending{Resolution: e.resolution}
	if e.resolution == wire.ResolutionPhone {
		out.Decision, out.Choice = e.decision, e.choice
	}
	return out, true
}

// Waiting reports a pending approval: its source and when it expires, so a
// caller can tell it was renewed.
func (s *Store) Waiting(requestID string) (wire.Approval, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.entries[requestID]
	if !ok || e.state != statePending {
		return wire.Approval{}, false
	}
	return e.a, true
}
