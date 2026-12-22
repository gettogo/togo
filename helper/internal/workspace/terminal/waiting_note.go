package terminal

import (
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/workspace/store"
)

// waitingText is what the chat says while its messages wait.
const waitingText = "Togo cannot find the agent's process, so new messages are waiting. They will appear here once it is found."

// waitingNoteAfter is how long messages may wait before the chat says so:
// longer than a look that fails once, and soon enough that a person sees
// within about ten seconds why the chat stands still. A variable for tests.
var waitingNoteAfter = 5 * time.Second

// waitingNote is the note of one conversation that messages wait (held).
// since is when they began to wait, zero while nothing is held; due that
// it is to be shown; shown that this process wrote it. It ends with the
// hold, however that ends, and every reading of a conversation that is not
// held takes away one an earlier helper left.
type waitingNote struct {
	since      time.Time
	due, shown bool
}

// checkWaiting marks the conversation to be written when its note is to
// come or go. Worker only.
func (t *Terminal) checkWaiting(c *conv) {
	n := &c.waiting
	if !t.held(c) {
		c.dirty = c.dirty || n.shown
		n.since, n.due = time.Time{}, false
		return
	}
	if n.since.IsZero() {
		n.since = time.Now()
	}
	if n.due || !c.entriesWait() {
		return
	}
	if left := waitingNoteAfter - time.Since(n.since); left > 0 {
		t.soon(left)
		return
	}
	n.due, c.dirty = true, true
}

// entriesWait reports whether anything the agent did is not written yet.
func (c *conv) entriesWait() bool {
	if len(c.pending) > 0 || c.hasRequests() {
		return true
	}
	for _, e := range c.runs {
		if e.dirty {
			return true
		}
	}
	return false
}

// sayWaiting puts into u whether the chat shows the note, and returns what
// to do once u is written. While held but not due, the store keeps what it
// has: a note an earlier helper wrote may still be true.
func (t *Terminal) sayWaiting(c *conv, u *store.ConversationUpdate) func() {
	held := t.held(c)
	if u == nil || c.historyOnly || held && !c.waiting.due {
		return func() {}
	}
	u.Waiting = &store.WaitingNote{}
	if held {
		u.Waiting.Item = &harness.Item{Kind: harness.KindNotice, Seq: 1, At: c.waiting.since,
			Notice: &harness.NoticeBody{Level: "warning", Code: harness.NoticeFallback, Text: waitingText}}
	}
	return func() { c.waiting.shown = held }
}
