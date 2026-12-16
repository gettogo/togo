package fakeapi

import (
	"context"
	"time"
)

// streamGate lets a test hold the streams the helper opens: the server
// has taken the connection and not yet begun the stream, as a stream that
// connects late (a dial refused while the agent started, retried after a
// backoff). A held stream starts where the journal ends when it is let
// go, as the real one starts at the moment it connects: what the agent
// wrote while it was held is not sent on it.
type streamGate struct {
	held    chan struct{} // nil when not held; closed by ReleaseStreams
	waiting int
	refuse  int // dials still to be answered with refuseStatus
	status  int
}

// streamHoldLimit bounds how long a held stream waits.
const streamHoldLimit = 30 * time.Second

// HoldStreams makes the streams opened from now wait until ReleaseStreams.
func (s *APIServer) HoldStreams() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.gate.held == nil {
		s.gate.held = make(chan struct{})
	}
}

// RefuseStreams answers the next n dials of a stream with status, as a
// server that listens before its stream route works.
func (s *APIServer) RefuseStreams(status, n int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.gate.refuse, s.gate.status = n, status
}

// streamRefused is the status to refuse this dial with, or 0.
func (s *APIServer) streamRefused() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.gate.refuse == 0 {
		return 0
	}
	s.gate.refuse--
	return s.gate.status
}

// ReleaseStreams lets the held streams begin.
func (s *APIServer) ReleaseStreams() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.gate.held != nil {
		close(s.gate.held)
		s.gate.held = nil
	}
}

// StreamsWaiting is how many streams are held now.
func (s *APIServer) StreamsWaiting() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.gate.waiting
}

// waitStreamGate holds a stream while HoldStreams holds them. It reports
// false when the client went away meanwhile.
func (s *APIServer) waitStreamGate(ctx context.Context) bool {
	s.mu.Lock()
	held := s.gate.held
	if held != nil {
		s.gate.waiting++
	}
	s.mu.Unlock()
	if held == nil {
		return true
	}
	defer func() {
		s.mu.Lock()
		s.gate.waiting--
		s.mu.Unlock()
	}()
	select {
	case <-held:
		return true
	case <-ctx.Done():
		return false
	case <-time.After(streamHoldLimit):
		return true
	}
}

// DropStreams ends every open stream, as a network drop: the helper's feed
// reconnects, and what is written meanwhile is not sent to it.
func (s *APIServer) DropStreams() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for c := range s.streams {
		close(c)
		delete(s.streams, c)
	}
}

// Streams is how many streams are open.
func (s *APIServer) Streams() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.streams)
}
