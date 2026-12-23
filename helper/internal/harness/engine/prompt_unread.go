package engine

import (
	"context"
	"time"

	"github.com/gettogo/togo/helper/internal/harness/source"
)

// unreadPrompt is the last prompt proven from the agent's own record. The
// proof can be ahead of the chat, which says whether the agent works. It
// belongs to the session, not to a prompt route: a route handed back and
// attached again finds it. A relaunch makes a new session, whose first
// read takes in the whole record.
type unreadPrompt struct {
	proof source.PromptIntake
	// until ends the wait, and is set when a prompt first has to wait: the
	// turn itself may run for hours before anything asks.
	until time.Time
	// changed is when another file or conversation was found in its place.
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
func (t *PromptTarget) Proved(got source.PromptIntake) {
	t.s.mu.Lock()
	t.s.unread = &unreadPrompt{proof: got}
	t.s.mu.Unlock()
}

// Barrier decides for a prompt a person sent at admitted (zero: before a
// restart). One sent after the wait ran out, or after the change was
// found, is a new decision and goes. A change found after the wait ran
// out still stops the prompts sent before it was found.
func (t *PromptTarget) Barrier(ctx context.Context, admitted time.Time, patience time.Duration) Barrier {
	s := t.s
	s.mu.Lock()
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
		if s.conv == "" {
			return false, true
		}
		id := got.ID
		if own, ok := s.phoneAlias[id]; ok {
			id = own
		}
		it, ok := s.e.log.Get(s.id, id)
		if !ok || it.TurnID == "" {
			return false, s.conv == got.Native
		}
		turn, ok := s.e.log.Get(s.id, it.TurnID)
		return ok && turn.Turn != nil, s.conv == got.Native
	}
	end, err := s.e.SourceEnd(ctx, s.id)
	if err != nil {
		return false, true
	}
	return end.Read.Position >= got.Position, end.Conversation == got.Native && end.Identity == got.Identity
}
