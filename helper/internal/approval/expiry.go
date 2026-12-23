package approval

import (
	"context"
	"time"

	"github.com/gettogo/togo/helper/internal/detect"
	"github.com/gettogo/togo/helper/internal/panelock"
	"github.com/gettogo/togo/helper/internal/wire"
)

// KeepOpen marks an ask the engine offered for an agent's question: at its
// lifetime the ask gets another one while still reports true, as a screen
// prompt that is still shown does. still is called with no store lock held,
// and may take the caller's own locks. A `togo ask` never gets one: its
// caller's timeout decides.
func (s *Store) KeepOpen(requestID string, still func() bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if e, ok := s.entries[requestID]; ok && e.a.Source == wire.SourceAsk {
		e.keep = still
	}
}

// Expire closes a pending approval as expired before its TTL: an ask whose
// caller stopped waiting can no longer act on an answer.
func (s *Store) Expire(requestID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if e, ok := s.entries[requestID]; ok && e.state == statePending {
		s.closeLocked(e, wire.ResolutionExpired)
	}
}

// expireAfterLocked runs expire for e's current lifetime at its stored
// expiry, so the expiry the phone is shown and the timer agree. Stamps are
// whole seconds: a lifetime under a second (tests) can be stamped already
// past, and its timer then runs for short instead. A lifetime renewed in
// the meantime has a later generation, and the timer of the earlier one
// then does nothing. Callers hold s.mu.
func (s *Store) expireAfterLocked(requestID string, e *entry, short time.Duration) {
	gen := e.gen
	d := e.a.ExpiresAt.Sub(s.cfg.Clock())
	if d <= 0 && short > 0 {
		d = short
	}
	time.AfterFunc(d, func() { s.expire(requestID, gen) })
}

// expire closes a still-pending approval at its TTL and later forgets it,
// once a late answer no longer needs to learn the outcome. A prompt that
// is still on the screen keeps its approval instead: the agent is still
// blocked, and someone away for longer than the TTL must still be able to
// answer it and be reminded of it. gen is the lifetime the timer was set
// for: one renewed since, by an answer, is left alone.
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
// for an agent's question, which lasts while that question is open. The
// timer and an answer can renew one lifetime at once: the second to finish
// finds it renewed and does nothing more.
func (s *Store) extend(requestID string) bool {
	return s.extendWith(context.Background(), requestID)
}

func (s *Store) extendWith(ctx context.Context, requestID string) bool {
	s.mu.Lock()
	e, ok := s.entries[requestID]
	if !ok {
		s.mu.Unlock()
		return false
	}
	gen := e.gen
	if e.state == statePending && e.a.Source == wire.SourceAsk && e.keep != nil {
		keep := e.keep
		s.mu.Unlock()
		// The engine's lock is taken inside keep: never with s.mu held.
		if !keep() {
			return false
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.renewOnceLocked(requestID, gen)
	}
	if e.state != statePending || e.a.Source == wire.SourceAsk || e.a.SessionID == nil {
		s.mu.Unlock()
		return false
	}
	sessionID, fingerprint, hook, agent := *e.a.SessionID, e.fingerprint, e.hookSubject, e.a.Agent
	s.mu.Unlock()

	// Renewal has its own lifetime. Keep the lease, not a caller's
	// cancellation: a disconnect does not expire an open question.
	held, release, err := panelock.Acquire(context.WithoutCancel(ctx), sessionID)
	if err != nil {
		return false
	}
	defer release()
	ctx, cancel := context.WithTimeout(held, 5*time.Second)
	defer cancel()
	screen, err := s.cfg.Tmux.CapturePane(ctx, target(sessionID))
	if err != nil {
		// A missed read cannot release keys still in doubt. The next
		// prompt observation or renewal can prove the dialog left.
		s.mu.Lock()
		defer s.mu.Unlock()
		return e.doubt && s.renewOnceLocked(requestID, gen)
	}
	// An approval a hook opened has no fingerprint until its prompt is
	// read: a prompt showing may be its own if it asks about the same thing.
	p, shown := detect.Detect(screen)
	if !shown || (fingerprint != "" && fingerprint != p.Fingerprint) ||
		(fingerprint == "" && !hookOwns(hook, agent, p.Subject)) {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if e.doubt && !sameDrawn(e.drawn, e.a.Command, e.a.Agent, screen, p) {
		return false
	}
	return s.renewOnceLocked(requestID, gen)
}

// renewOnceLocked renews requestID's lifetime gen if it is still pending,
// and reports whether it lasts: renewed here, or already by another
// renewal of the same lifetime. Callers hold s.mu.
func (s *Store) renewOnceLocked(requestID string, gen uint64) bool {
	e, ok := s.entries[requestID]
	if !ok || e.state != statePending {
		return false
	}
	if e.gen == gen {
		s.renewLocked(requestID, e)
	}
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
