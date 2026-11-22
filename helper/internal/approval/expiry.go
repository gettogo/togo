package approval

import (
	"context"
	"time"

	"github.com/gettogo/togo/helper/internal/detect"
	"github.com/gettogo/togo/helper/internal/wire"
)

// expireAfterLocked runs expire for e's current lifetime after d. A
// lifetime renewed in the meantime has a later generation, and the timer
// of the earlier one then does nothing. Callers hold s.mu.
func (s *Store) expireAfterLocked(requestID string, e *entry, d time.Duration) {
	gen := e.gen
	time.AfterFunc(d, func() { s.expire(requestID, gen) })
}

// expire closes a still-pending approval at its TTL and later forgets it,
// once a late answer no longer needs to learn the outcome. A prompt that
// is still on the screen keeps its approval instead: the agent is still
// blocked, and someone away for longer than the TTL must still be able to
// answer it and be reminded of it. gen is the lifetime the timer was set
// for: one renewed since, by an answer that came first, is left alone.
func (s *Store) expire(requestID string, gen uint64) {
	if !s.current(requestID, gen) || s.extend(requestID) {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.entries[requestID]
	if !ok || e.gen != gen {
		return
	}
	if e.state == statePending {
		s.closeLocked(e, wire.ResolutionExpired)
		time.AfterFunc(s.cfg.TTL, func() { s.forget(requestID) })
		return
	}
	delete(s.entries, requestID)
}

// extend gives a pending screen or hook approval another TTL when its
// prompt is still shown, and announces the new expiry. Asks are not on the
// pane: their caller's timeout decides, except an ask the engine offered
// for an agent's question, which lasts while that question is open.
func (s *Store) extend(requestID string) bool {
	s.mu.Lock()
	e, ok := s.entries[requestID]
	if ok && e.state == statePending && e.a.Source == wire.SourceAsk && e.keep != nil {
		keep := e.keep
		s.mu.Unlock()
		// The engine's lock is taken inside keep: never with s.mu held.
		if !keep() {
			return false
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		if e, ok = s.entries[requestID]; !ok || e.state != statePending {
			return false
		}
		s.renewLocked(requestID, e)
		return true
	}
	if !ok || e.state != statePending || e.a.Source == wire.SourceAsk || e.a.SessionID == nil {
		s.mu.Unlock()
		return false
	}
	sessionID, fingerprint, hook, agent := *e.a.SessionID, e.fingerprint, e.hookSubject, e.a.Agent
	s.mu.Unlock()

	mu := s.lockFor(sessionID)
	mu.Lock()
	defer mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	screen, err := s.cfg.Tmux.CapturePane(ctx, target(sessionID))
	if err != nil {
		return false
	}
	// An approval a hook opened has no fingerprint until its prompt is
	// read: a prompt showing may be its own if it asks about the same thing.
	if p, shown := detect.Detect(screen); !shown || (fingerprint != "" && fingerprint != p.Fingerprint) ||
		(fingerprint == "" && !hookOwns(hook, agent, p.Subject)) {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if e, ok = s.entries[requestID]; !ok || e.state != statePending {
		return false
	}
	s.renewLocked(requestID, e)
	return true
}

// current reports whether requestID is still in lifetime gen, or is gone.
func (s *Store) current(requestID string, gen uint64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.entries[requestID]
	return !ok || e.gen == gen
}

// dueLocked reports whether e is pending past its expiry. Callers hold s.mu.
func (s *Store) dueLocked(e *entry) bool {
	return e.state == statePending && e.a.ExpiresAt != nil && !s.cfg.Clock().Before(*e.a.ExpiresAt)
}

// renewLocked gives e another TTL and announces its new expiry. Callers
// hold s.mu.
func (s *Store) renewLocked(requestID string, e *entry) {
	exp := wire.Stamp(s.cfg.Clock()).Add(s.cfg.TTL)
	e.a.ExpiresAt = &exp
	e.gen++
	s.expireAfterLocked(requestID, e, s.cfg.TTL)
	s.cfg.Pub.Publish(wire.EventApprovalOpen, e.a.SessionID, openEvent(e))
}
