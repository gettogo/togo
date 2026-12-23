package engine

import (
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
)

// An answer of version 1 names an item by its id alone. Codex numbers its
// requests, and starts over in a new process, so an answer made for one
// that has closed can arrive when another is open under its number. Which
// of the two it was made for cannot be told. So from the second request on
// a number takes only an answer that is tied to its question (WithQuestion):
// the approval offered for it, whose request id is never used twice, and
// the workspace.

// askSeen is the last question published under an item id that its
// transport uses again: one with an Occurrence. Other ids name one question
// for good.
type askSeen struct {
	key    string // its occurrence
	asks   string // what it asks
	closed bool   // answered, or gone with its agent or its conversation
	reused bool   // another was asked under the id before it
}

// askSeenLocked notes a question about to be published.
func (s *sess) askSeenLocked(it harness.Item) {
	key, answered := it.Question.Occurrence, len(it.Question.Answered) > 0
	if key == "" {
		return
	}
	q := *it.Question
	q.Occurrence, q.Answerable = "", nil
	it.Question, it.At = &q, time.Time{}
	asks := asksOf(it)
	was, ok := s.asksSeen[it.ID]
	switch {
	case !ok:
		was = askSeen{key: key}
	case answered || key == was.key:
	case was.closed || was.asks != asks:
		was = askSeen{key: key, reused: true}
	default:
		// Still open and asking the same: a connection made anew names
		// the requests it finds waiting again.
		was.key = key
	}
	was.asks, was.closed = asks, was.closed || answered
	if s.asksSeen == nil {
		s.asksSeen = map[string]askSeen{}
	}
	s.asksSeen[it.ID] = was
}

// asksGoneLocked notes that no question asked so far waits any more.
func (s *sess) asksGoneLocked() {
	for id, a := range s.asksSeen {
		a.closed = true
		s.asksSeen[id] = a
	}
}
