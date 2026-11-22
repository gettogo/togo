package enginetest

import "time"

// historyGate lets a test hold the answer of the messages route of
// OpenCode 1.x and Kilo Code (apihistory1.go), which the helper asks for
// as soon as the stream names the conversation. Real scheduling may answer
// it late; a held answer waits until ReleaseHistory, or until the agent
// has written more than the journal held when the request came, the
// latest it can come: a scenario that writes on before the helper has its
// past then gets an answer with the new turns in it.
type historyGate struct {
	held  chan struct{} // nil when not held; closed by ReleaseHistory
	from  int64         // the journal's size when HoldHistory was called
	reads []HistoryRead
	// slow is how long the next answer takes whatever the agent writes
	// meanwhile (SlowHistory): a long past read while the stream goes on.
	slow time.Duration
}

// HistoryRead is one answer of the messages route: the journal's size
// when the request came, and when it was answered.
type HistoryRead struct {
	Asked, Answered int64
}

// historyHoldLimit bounds how long a held answer waits.
const historyHoldLimit = 30 * time.Second

// HoldHistory makes the next answer of the messages route wait (see
// historyGate).
func (s *APIServer) HoldHistory() {
	from := s.size()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.hist.held == nil {
		s.hist.held, s.hist.from = make(chan struct{}), from
	}
}

// SlowHistory makes the next answer of the messages route take d, however
// much the agent writes meanwhile: a large past that takes long to read.
func (s *APIServer) SlowHistory(d time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.hist.slow = min(d, historyHoldLimit)
}

// HeldFrom is the journal's size when HoldHistory was called: what the
// agent had written when the helper started.
func (s *APIServer) HeldFrom() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.hist.from
}

// ReleaseHistory lets a held answer of the messages route go.
func (s *APIServer) ReleaseHistory() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.hist.held != nil {
		close(s.hist.held)
		s.hist.held = nil
	}
}

// HistoryReads lists the answers of the messages route, in order.
func (s *APIServer) HistoryReads() []HistoryRead {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]HistoryRead(nil), s.hist.reads...)
}

// waitHistory holds an answer of the messages route while HoldHistory
// holds it. It returns the journal's size when the request came.
func (s *APIServer) waitHistory() int64 {
	asked := s.size()
	s.mu.Lock()
	held, slow := s.hist.held, s.hist.slow
	s.hist.slow = 0
	s.mu.Unlock()
	if slow > 0 {
		time.Sleep(slow)
	}
	if held == nil {
		return asked
	}
	deadline := time.Now().Add(historyHoldLimit)
wait:
	for s.size() == asked && time.Now().Before(deadline) {
		select {
		case <-held:
			break wait
		case <-time.After(10 * time.Millisecond):
		}
	}
	// One answer is held: the reads after it (a helper restart's) answer
	// at once.
	s.ReleaseHistory()
	return asked
}

// readHistory records an answer of the messages route: read is how much
// of the journal it was built from.
func (s *APIServer) readHistory(asked, read int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.hist.reads = append(s.hist.reads, HistoryRead{Asked: asked, Answered: read})
}
