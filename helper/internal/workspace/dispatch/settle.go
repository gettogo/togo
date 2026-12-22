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
// What it returns is what the last look saw. refuse says the send must not
// go whatever that shows: the wait ran out before the lane was free, or
// something happened during it that the sender did not see.
func (l *Lane) settle(ctx context.Context, b Binding, ok bool) (_ Binding, _, refuse bool) {
	wait, cancel := context.WithTimeout(ctx, settlePatience)
	defer cancel()
	var first *projection
	for pause := 10 * time.Millisecond; ; pause = min(2*pause, 100*time.Millisecond) {
		// An incomplete look has counted what it read, so it is a baseline
		// too: what is read after it may hold more than a turn's end.
		if l.initial.sameProcess(b) {
			if first == nil {
				seen := b
				first = &projection{seen: &seen, ownPrompt: l.ownPrompt(b)}
			} else if unseen(first, b) {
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
			return b, ok, true
		case <-l.closed:
			return b, false, false
		case <-time.After(pause):
		}
		next, nextOK := l.binding(wait)
		if wait.Err() != nil && !l.initial.sameProcess(next) {
			// Cut off by the bound, this look says nothing.
			return b, ok, true
		}
		b, ok = next, nextOK
	}
}

// unseen says b counted something since the first look that its sender did
// not see: anything but the end of the turn that look showed running, or
// one run of the turn of the lane's own last prompt. A run counts its
// beginning and its end, or one event when it was first read as over. More
// means the turn ran again, which the mapper counts under the same prompt.
func unseen(first *projection, b Binding) bool {
	was := first.seen
	if b.Events == was.Events {
		return false
	}
	t := b.LastTurn
	if was.ActiveRun != "" && b.ActiveRun == "" && t.Native == was.ActiveRun && t.First <= was.Events && b.Events == was.Events+1 {
		return false
	}
	own := first.ownPrompt != "" && t.Prompt == first.ownPrompt && t.First == was.Events+1 && t.Count <= 2 && b.Events == was.Events+t.Count
	return !own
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
