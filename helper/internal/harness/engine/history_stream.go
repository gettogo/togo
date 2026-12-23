package engine

import "time"

// A stream feed sends what happens from the moment it connects; what came
// before is read from the conversation's past. A read made before the
// stream connected can miss what the agent wrote in between: after a
// relaunch the stream's first dial can come before the agent listens and
// the next waits out a backoff, and a prompt sent from the phone in that
// gap was in neither, so its send was reported as not taken although the
// agent had it. So the past of a feed whose stream has neither connected
// nor been refused is read once it has: one read after the stream covers
// a start, a relaunch and a helper restart.
//
// A chat must not stay empty because its stream never connects: when a
// dial is refused, or after historyHold, the past is read anyway, and once
// more if the stream connects later. A stream that drops and comes back is not read for.

// historyHold is how long a read of the past waits for its stream. The
// stream dials at once and again 0.5, 1.5 and 3.5 s later (httpsrc
// BackoffMin, doubling): 4 s takes in an agent that starts listening
// within those dials, and keeps a chat whose stream never comes from
// waiting longer for its past than a slow start takes anyway.
const historyHold = 4 * time.Second

// historyGate is the read of the past waiting for its stream.
type historyGate struct {
	waiting *pastRead
	pending *pendingRetry
	// early: the read began before the stream connected, after historyHold
	// or because a dial was refused; it is made again once when the stream
	// connects.
	early bool
}

type pastRead struct{ mapper, feed string }

// putOffPastLocked keeps the read of feed's past until its stream
// connects or is refused, at most historyHold. It reports whether it did.
func (s *sess) putOffPastLocked(mapper, feed string) bool {
	run := s.feeds[feed]
	if run == nil || !run.stream || run.opened {
		return false
	}
	if run.refused {
		s.histGate.early = true // the next dial may still connect
		return false
	}
	if s.histGate.waiting != nil {
		return true
	}
	w := &pastRead{mapper: mapper, feed: feed}
	s.histGate.waiting = w
	time.AfterFunc(s.e.scaled(historyHold), func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.histGate.waiting != w || s.ctx.Err() != nil {
			return
		}
		s.histGate.waiting = nil
		s.histGate.early = true
		s.readPastLocked(w.mapper, w.feed, true)
	})
	return true
}

// streamAnsweredLocked is the stream of run answering a dial: the read
// that waited for it goes now, and one made before it connected is made
// again, once.
func (s *sess) streamAnsweredLocked(run *feedRun) {
	if w := s.histGate.waiting; w != nil && w.feed == run.name {
		s.histGate.waiting = nil
		s.histGate.early = !run.opened
		s.readPastLocked(w.mapper, w.feed, true)
		return
	}
	f, ok := s.ad.Feeds[run.name]
	if !run.opened || !s.histGate.early || !ok || f.History == nil {
		return
	}
	s.histGate.early = false
	if h := s.held; h != nil {
		if h.feed == run.name {
			h.again = true // the read under way began before the stream
		}
		return
	}
	s.hydrated = ""
	s.readPastLocked(f.Mapper, run.name, true)
}

// readAgainLocked starts the read that a stream connecting during the read
// held means for, and reports whether it did. It keeps the same held
// records, so a send that waits for its prompt's record goes on waiting
// through it as through the first (confirm.go).
func (s *sess) readAgainLocked(held *heldRecords, mapper, feed, conv string, gen uint64) bool {
	if held == nil || !held.again || s.ctx.Err() != nil {
		return false
	}
	held.recs, held.again = nil, false
	s.held = held
	go s.e.hydrate(s, mapper, feed, conv, gen)
	return true
}
