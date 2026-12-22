package dispatch

import (
	"context"
	"time"
)

// settlePatience bounds how long a "now" send waits at the gate for the
// lane to finish with the prompt before it. It is longer than the reader's
// slowest ordinary look (one second) and shorter than nowPatience.
const settlePatience = 2 * time.Second

// settle is the gate's look at the lane for a "now" send. A reply can be
// over on every screen while the lane still holds the prompt that began
// it: its proof was not looked at yet, or its receipt is written and the
// projection not yet let go of. The same moment can leave the binding a
// few entries behind the agent. Both end by themselves, so settle asks the
// reader to look now and waits for them. It lets nothing past: the caller
// still refuses on what is left, and an agent at work, an open request, an
// unreadable wait or a prompt not yet claimed ends the wait at once.
//
// acted says a run or request began or ended since the first complete
// look: the send would land after something its sender did not see.
func (l *Lane) settle(ctx context.Context, b Binding, ok bool) (_ Binding, _, acted bool) {
	wait, cancel := context.WithTimeout(ctx, settlePatience)
	defer cancel()
	var first *Binding
	for pause := 10 * time.Millisecond; ; pause = min(2*pause, 100*time.Millisecond) {
		if ok {
			if first == nil {
				seen := b
				first = &seen
			} else if b.Events != first.Events {
				return b, ok, true
			}
		}
		if !l.settling(b, ok) {
			return b, ok, false
		}
		select {
		case l.look <- struct{}{}:
		default:
		}
		select {
		case <-wait.Done():
			return b, ok, false
		case <-l.closed:
			return b, false, false
		case <-time.After(pause):
		}
		next, nextOK := l.binding(wait)
		if wait.Err() != nil {
			return b, ok, false
		}
		b, ok = next, nextOK
	}
}

// settling says only the lane's own bookkeeping is in the way.
func (l *Lane) settling(b Binding, ok bool) bool {
	if len(b.OpenRequests) > 0 || b.Unsure || ok && !b.idle() {
		return false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, p := range l.items {
		if !p.claimed.Load() {
			return false
		}
	}
	if !ok {
		// The end of a turn may be among the entries still to be read, so
		// a run in an incomplete binding does not decide.
		return b.Passing && b.Identity == "agent" && b.Availability == "online" && l.initial.sameProcess(b)
	}
	return l.uncertain == "" && (len(l.items) > 0 || l.readers.Load() > 0)
}
