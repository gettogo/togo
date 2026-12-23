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

// Proved notes a proven prompt before its receipt lets the next one go. A
// proof that arrives after the agent moved on is of the old conversation.
func (t *PromptTarget) Proved(got source.PromptIntake) {
	t.s.mu.Lock()
	defer t.s.mu.Unlock()
	if t.s.conv == "" || t.s.conv == got.Native {
		t.s.unread = &unreadPrompt{proof: got}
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
	s.mu.Unlock()
	if u == nil {
		return BarrierClear
	}
	read, same := t.readPast(ctx, u.proof)
	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.unread != u {
		return BarrierWait
	}
	if !same && u.changed.IsZero() {
		u.changed = now
	}
	if !u.changed.IsZero() {
		if admitted.After(u.changed) {
			return BarrierClear
		}
		return BarrierChanged
	}
	if read {
		s.unread = nil
		return BarrierClear
	}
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

// readPast reports whether the chat has read the turn of a proven prompt,
// at least its start, and whether the record is still the one it was
// proven in. No answer this time is neither.
func (t *PromptTarget) readPast(ctx context.Context, got source.PromptIntake) (read, same bool) {
	s := t.s
	if s.openCode2() {
		// The events name messages, not places. Seeing the prompt is not
		// enough: the turn it starts is an event of its own.
		s.mu.Lock()
		defer s.mu.Unlock()
		m, ok := s.mappers[s.ad.Feeds["events"].Mapper].(harness.TurnReader)
		return ok && m.TurnRead(got.ID), true
	}
	end, err := s.e.SourceEnd(ctx, s.id)
	if err != nil {
		return false, true
	}
	return end.Read.Position >= got.Position, end.Identity == got.Identity
}
