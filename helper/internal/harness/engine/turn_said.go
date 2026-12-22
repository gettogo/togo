package engine

// Two parts say a turn is done: the engine, turnSettle after the agent's
// event stream told of its end, and the pane watcher, once the pane was
// silent for the idle window. That window can be set to a minute and more,
// and a pane that goes on drawing starts it again, so the second can come
// long after doneDedupe's window (daemon) and pass for another turn's. The
// hub's "working" of such a pane also outlasts feedTrust, and its end then
// looks to the engine like a second one. So a session on its agent's own
// stream remembers which turn it called done: that turn is said once.

// saidTurn is the turn last called done.
type saidTurn struct {
	is   bool
	turn string // the mapper's id for it, "" when it names none
	// blind: the stream broke off since. Turns may have passed unseen, so
	// the pane's silence counts again.
	blind bool
	seen  string // the turn last seen running
}

// turnSeenLocked takes the mappers' word on the turn. One that runs, and is
// not the turn already said, starts another whose end is to be told.
func (s *sess) turnSeenLocked(turn string, working bool) {
	if !working || !s.ad.ownStream() || (s.said.is && turn != "" && turn == s.said.turn) {
		return
	}
	starts := s.said.is || s.said.seen != turn
	s.said = saidTurn{seen: turn}
	if starts && s.e.cfg.TurnStarted != nil {
		s.e.cfg.TurnStarted(s.id)
	}
}

// sayDoneLocked records that the last turn is called done now; false when
// it was already.
func (s *sess) sayDoneLocked() bool {
	if !s.ad.ownStream() {
		return true
	}
	if s.said.is {
		return false
	}
	s.said = saidTurn{is: true, turn: s.said.seen, seen: s.said.seen}
	return true
}

// DoneSaid reports whether the session's last turn was called done from its
// agent's own event stream, which has not broken off since.
func (e *Engine) DoneSaid(id string) bool {
	e.mu.Lock()
	s, ok := e.sessions[id]
	e.mu.Unlock()
	if !ok || s.ad == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.said.is && !s.said.blind
}
