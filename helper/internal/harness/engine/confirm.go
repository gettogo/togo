package engine

import (
	"context"
	"time"
)

// A prompt counts as sent when the agent's record of it arrives: through
// the agent's input routes (awaitRecord, OpenCode 1.x and Kilo Code), and
// after a send that crossed a new conversation (awaitMovedRecord, every
// adapter). Both waits run with the session's typing lock held.
//
// While a conversation's past is read, the stream's records are held and
// mapped when the read ends (history.go), so a record that came may not be
// seen yet. A wait does not end during the first such read it sees, nor
// during the read made again because the stream connected while it ran
// (history_stream.go); it never waits through another one, and both waits
// of one send together end at confirmCap. A read is bounded by historyTimeout, and it maps the
// held records under the lock it ends under, so the next look after it
// sees the record.

// confirmCap is the longest the waits of one send last together: one wait
// for the record and one history read. At 25 s it stays under the app's
// 30 s time-out for a harness call, so the phone does not give up on a
// send the helper goes on to confirm.
const confirmCap = recordWait + historyTimeout

// confirmFloor is the least a wait for the agent to confirm something lasts
// when tests scale the engine's waits down: its record of a prompt, the
// idle a stop waits for, a mode that changed, a line that let go of what
// was typed, a dialog that closed. Such a wait ends as soon as the
// confirmation comes, and when it does not come the user is told the
// action failed. Scaled to a quarter second, a test machine under load
// missed confirmations the agent had made (a prompt reported not taken, a
// stop reported as still working). At full scale it changes nothing.
const confirmFloor = 2 * time.Second

// confirmWait is d scaled, but no shorter than confirmFloor or d itself.
func (e *Engine) confirmWait(d time.Duration) time.Duration {
	return max(e.scaled(d), min(d, confirmFloor))
}

// confirmClock times the waits of one send.
type confirmClock struct {
	limit time.Time
	read  *heldRecords // the history read a wait went on through
}

// start notes when the first wait began and returns it.
func (c *confirmClock) start(e *Engine) time.Time {
	now := time.Now()
	if c.limit.IsZero() {
		c.limit = now.Add(e.confirmWait(recordWait) + e.confirmWait(historyTimeout))
	}
	return now
}

// overLocked reports whether a wait meant to end at end is over: past the
// cap, or past end with no history read in progress but the first one seen.
func (c *confirmClock) overLocked(s *sess, end time.Time) bool {
	now := time.Now()
	if !now.Before(c.limit) {
		return true
	}
	if h := s.held; h != nil && (c.read == nil || c.read == h) {
		c.read = h
		return false
	}
	// A stream feed whose dial has been refused since the agent was
	// started (it does not listen yet) has not had the chance to show the
	// prompt, and its first record reads the past: wait for it, to the
	// cap. A feed that is not a stream, or whose route was refused, is not
	// waited for (feedPendingLocked).
	if s.feedPendingLocked() {
		return false
	}
	return !now.Before(end)
}

// awaitRecord waits up to recordWait for the agent's record of the prompt
// noted as id (a record with the prompt's own text, in whatever conversation
// it lands in: the chat follows it there). It reports whether it came, and
// how long it waited.
func (e *Engine) awaitRecord(ctx context.Context, s *sess, id string, c *confirmClock) (bool, time.Duration) {
	began := c.start(e)
	end := began.Add(e.confirmWait(recordWait))
	for {
		s.mu.Lock()
		got := s.matchedLocked(id)
		over := !got && c.overLocked(s, end)
		s.mu.Unlock()
		if got || over {
			return got, time.Since(began)
		}
		select {
		case <-ctx.Done():
			return false, time.Since(began)
		case <-time.After(e.scaled(recordPoll)):
		}
	}
}

// awaitMovedRecord waits, after sending returned, for the agent's record of
// prompt id in the conversation the chat moved to while it was sent. It
// returns when the record matched the note, the note is gone, or the wait
// is over.
func (e *Engine) awaitMovedRecord(ctx context.Context, s *sess, gen uint64, id string, c *confirmClock) {
	end := c.start(e).Add(e.confirmWait(movedWait))
	for {
		s.mu.Lock()
		done := s.convGen == gen
		if !done {
			done = true
			for _, p := range s.phone {
				if p.id == id {
					done = p.matched
				}
			}
		}
		over := !done && c.overLocked(s, end)
		s.mu.Unlock()
		if done || over {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(e.scaled(readyPoll)):
		}
	}
}
