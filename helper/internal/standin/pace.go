package standin

import (
	"context"
	"time"

	"github.com/gettogo/togo/helper/internal/harness/sessiongen"
)

// pollEvery is how often a pause looks for a reason to end early.
const pollEvery = 20 * time.Millisecond

// pacer is the clock of a played turn: its pauses are real time divided by
// scale (1 in a real run; the e2e host sets more for tests, ctl.TimeScale),
// and it ends early when the agent is told to quit or stopped reports true.
type pacer struct {
	ctx     context.Context
	scale   float64
	now     func() time.Time
	stopped func() bool // the turn was interrupted; may be nil
}

// pace is the pacer as the session generator wants it.
func (p pacer) pace() sessiongen.Pace {
	return sessiongen.Pace{Now: p.now, Wait: p.wait}
}

// wait pauses for d at the pacer's tempo and reports whether the turn goes
// on.
func (p pacer) wait(d time.Duration) bool {
	if p.scale > 1 {
		d = time.Duration(float64(d) / p.scale)
	}
	deadline := time.NewTimer(d)
	defer deadline.Stop()
	poll := time.NewTicker(pollEvery)
	defer poll.Stop()
	for {
		if p.ctx.Err() != nil || (p.stopped != nil && p.stopped()) {
			return false
		}
		select {
		case <-p.ctx.Done():
			return false
		case <-deadline.C:
			return p.ctx.Err() == nil && (p.stopped == nil || !p.stopped())
		case <-poll.C:
		}
	}
}
