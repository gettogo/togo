package engine

import (
	"context"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/source"
)

// unreadPrompt is the last prompt proven from the agent's own record. The
// proof can be ahead of the chat, which says whether the agent works. It
// belongs to the session, not to a prompt route: a route handed back and
// attached again finds it. A relaunch makes a new session, whose first
// read takes in the whole record. Another conversation in the same session
// ends it (startOverLocked): what ran in the old one holds nothing there.
type unreadPrompt struct {
	proof source.PromptIntake
	// until ends the wait, and is set when a prompt first has to wait: the
	// turn itself may run for hours before anything asks.
	until time.Time
	// changed is when another file was found in its place.
	changed time.Time
}

// Barrier is whether the prompt before this one has been read.
type Barrier int

const (
	// BarrierClear lets the prompt go.
	BarrierClear Barrier = iota
	// BarrierWait: not read yet. Look again.
	BarrierWait
	// BarrierExpired: it was not read in time.
	BarrierExpired
	// BarrierChanged: the record it was proven in is no longer there.
	BarrierChanged
)

// Proved notes a proven prompt before its receipt lets the next one go.
// A retired reader must leave both the proof and receipt to its successor.
func (t *PromptTarget) Proved(got source.PromptIntake) bool {
	s := t.s
	s.mu.Lock()
	defer s.mu.Unlock()
	if !t.Current() {
		return false
	}
	if s.conv == "" || s.conv == got.Native {
		s.unread = &unreadPrompt{proof: got}
		s.releaseReadTurnLocked()
	}
	return true
}

// OpenCode names messages, not positions. Clear the hold as soon as both
// the proof and its turn have arrived, in either order. Many turns at the
// desk can push the ID out of the mapper before another prompt asks.
func (s *sess) releaseReadTurnLocked() {
	if s.unread == nil || !s.openCode2() {
		return
	}
	m, ok := s.mappers[s.ad.Feeds["events"].Mapper].(harness.TurnReader)
	if ok && m.TurnRead(s.unread.proof.ID) {
		s.unread = nil
	}
}

// Barrier decides for a prompt a person sent at admitted (zero: before a
// restart). One sent after the wait ran out, or after the change was
// found, is a new decision and goes. A change found after the wait ran
// out still stops the prompts sent before it was found.
func (t *PromptTarget) Barrier(ctx context.Context, admitted time.Time, patience time.Duration) Barrier {
	s := t.s
	s.mu.Lock()
	if u := s.unread; u != nil && s.conv != "" && s.conv != u.proof.Native {
		s.unread = nil // first named after the proof, as another one
	}
	u := s.unread
	if u == nil {
		s.mu.Unlock()
		return BarrierClear
	}
	if s.openCode2() {
		defer s.mu.Unlock()
		return u.wait(admitted, time.Now(), patience)
	}
	s.mu.Unlock()
	end, err := s.e.SourceEnd(ctx, s.id)
	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.unread != u {
		return BarrierWait
	}
	if err == nil && end.Identity != u.proof.Identity && u.changed.IsZero() {
		u.changed = now
	}
	if !u.changed.IsZero() {
		if admitted.After(u.changed) {
			return BarrierClear
		}
		return BarrierChanged
	}
	if err == nil && end.Read.Position >= u.proof.Position {
		s.unread = nil
		return BarrierClear
	}
	return u.wait(admitted, now, patience)
}

func (u *unreadPrompt) wait(admitted, now time.Time, patience time.Duration) Barrier {
	if u.until.IsZero() {
		u.until = now.Add(patience)
	}
	switch {
	case now.Before(u.until):
		return BarrierWait
	case admitted.After(u.until):
		return BarrierClear
	}
	return BarrierExpired
}
