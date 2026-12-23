package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/source/httpsrc"
)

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
	is bool
	// lost is when the stream first broke off since, zero when it did not.
	// A turn may have passed unseen after it.
	lost time.Time
	seen string // the turn last seen running
	// adrift: the stream came back in the middle of the turn, so the mapper
	// let go of it (lostTrack) and nobody has said since whether it runs.
	adrift bool
}

// turnSeenLocked takes the mappers' word on the turn; was is what they said
// before. One that runs after none did, or under another name, is one whose
// end is to be told. Only another name makes that end a new one for those who
// take two dones close together for one.
func (s *sess) turnSeenLocked(turn string, was, working bool) {
	if !working || !s.ad.ownStream() || (was && turn == s.said.seen) {
		return
	}
	starts := turn != s.said.seen || turn == "" && s.said.is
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
	s.said = saidTurn{is: true, seen: s.said.seen}
	return true
}

// streamLostLocked notes that the stream broke off after the turn was said.
func (s *sess) streamLostLocked() {
	if s.said.is && s.said.lost.IsZero() {
		s.said.lost = s.e.cfg.Now()
	}
}

// DoneSaid reports whether the session's last turn was called done from its
// agent's own event stream, and when that stream broke off since (zero: it
// did not). Work the pane showed after that is of a turn nobody told of.
func (e *Engine) DoneSaid(id string) (said bool, lost time.Time) {
	e.mu.Lock()
	s, ok := e.sessions[id]
	e.mu.Unlock()
	if !ok || s.ad == nil {
		return false, time.Time{}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.said.is, s.said.lost
}

// followTurnLocked looks at a mapped record for a turn the stream lost track
// of. A stream that comes back in the middle of a turn may have missed its
// end, so the mapper no longer says it runs. That is no end: nothing is
// called done for it, and it counts as running for the pane watcher, whose
// own bound (maxVouched) ends the wait if no word ever comes. The session is
// asked where its adapter names a route for that (settle); a sign that the
// turn runs, or its end on the stream, settles it too. was is whether the
// mappers said a turn ran before the record.
func (s *sess) followTurnLocked(mapper string, rec harness.Record, was bool, items []harness.Item) {
	if !s.ad.ownStream() {
		return
	}
	if isReconnected(rec) {
		// A turn adrift already is asked for again: the answer before may
		// have failed, and the turn can have ended in this gap.
		if s.said.adrift || was && !s.feedWorking {
			s.said.adrift = true
			s.drifts++
			go s.e.settleAdrift(s, mapper, rec.Source, s.conv, s.drifts)
		}
		return
	}
	if !s.said.adrift || !endsTurn(items) {
		return
	}
	s.said.adrift = false
	s.feedEndedAt = s.e.cfg.Now()
	if s.working {
		// Only the hub's word on the pane still said so; the end the stream
		// told outweighs it now (feedTrust).
		s.setWorkingLocked(s.stateLocked()["working"] == "true")
		return
	}
	// Nothing said the turn ran, so its end is no change that
	// setWorkingLocked would see.
	s.turnEnds++
	s.afterTurnLocked()
}

// settleAdrift asks the agent's server whether the conversation still runs
// and gives the mapper the answer. drift names the loss it asks for: an
// answer that comes after something else settled the turn, or after a later
// loss (of this turn or a newer one), says nothing about the turn now.
func (e *Engine) settleAdrift(s *sess, mapper, feed, conv string, drift uint64) {
	h := s.ad.Feeds[feed].History
	if h == nil || h.Settle == nil || !conversationID.MatchString(conv) {
		return
	}
	ctx, cancel := context.WithTimeout(s.ctx, historyTimeout)
	recs := e.readSettle(ctx, s, h.Settle, conv)
	cancel()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ctx.Err() != nil || s.conv != conv || !s.said.adrift || s.drifts != drift {
		return
	}
	for _, raw := range recs {
		s.recordLocked(mapper, harness.Record{Source: feed, At: e.cfg.Now(), Data: e.red.JSON(raw)})
	}
}

func isReconnected(rec harness.Record) bool {
	if len(rec.Data) > 128 || !bytes.Contains(rec.Data, []byte(httpsrc.Reconnected)) {
		return false
	}
	var ev struct {
		Type string `json:"type"`
	}
	return json.Unmarshal(rec.Data, &ev) == nil && ev.Type == httpsrc.Reconnected
}

// endsTurn reports whether items hold the end of a turn of the conversation
// itself, not of an agent it started.
func endsTurn(items []harness.Item) bool {
	for _, it := range items {
		if it.Kind == harness.KindTurn && it.Turn != nil && it.Parent == "" && it.Turn.State != harness.StateRunning {
			return true
		}
	}
	return false
}
