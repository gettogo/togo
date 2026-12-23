package terminal

import (
	"context"
	"time"

	"github.com/gettogo/togo/helper/internal/workspace/store"
)

// A helper that starts again does not know which requests the last one
// left open in the record, and so could never close them. Before it first
// brings a session's requests in line, it reads them back from the store:
// every request still open in the session's conversations, however far
// back in their history it was asked, with the agent's own names for it
// and its run.

// openReader is the part of the store a starting helper reads back from.
type openReader interface {
	OpenRequests(ctx context.Context, session string) ([]store.OpenRequest, error)
}

// recoverOnce reads them back the first time it is asked in this process.
// It reports false when the store could not be read.
func (t *Terminal) recoverOnce(ctx context.Context, s *sessionState) bool {
	if rd, ok := t.store().(openReader); ok && !s.recovered && !t.recoverOpen(ctx, rd, s) {
		return false
	}
	s.recovered = true
	return true
}

// recoverOpen records the session's open requests as open in this
// process. It reports false when the store could not be read; the
// session is then read back again later and nothing is closed meanwhile.
func (t *Terminal) recoverOpen(ctx context.Context, rd openReader, s *sessionState) bool {
	open, err := rd.OpenRequests(ctx, s.id)
	if err != nil {
		return false
	}
	for _, q := range open {
		if q.Linked != "" {
			if s.linked == nil {
				s.linked = map[string]bool{}
			}
			s.linked[q.Linked] = true
		}
		c := t.convs[q.ConversationID]
		if c == nil {
			c = newConv(q.ConversationID, s.id, "", t.feed)
			c.created, c.availability, c.readBack = true, "offline", true
			t.convs[q.ConversationID] = c
		}
		if e := c.reqs[q.Native]; e != nil && !e.closed {
			continue
		}
		c.reqs[q.Native] = &reqEntry{open: store.RequestUpdate{RunNative: q.RunNative, Native: q.Native, Occurrence: q.Occurrence, Question: q.Question,
			Action: q.Action, Choices: q.Choices, Form: q.Form, ResponseMode: q.ResponseMode, ExpiresAt: q.ExpiresAt, Unanswerable: q.Unanswerable, Picks: q.Picks, State: "open"}}
		c.markBefore(q.Native) // a process before this helper asked it
		if store.IsMadeUpRun(q.RunNative) && c.runs[q.RunNative] == nil {
			// The run made up for it ends with it, whoever closes it: the
			// agent never says anything of that run.
			c.runs[q.RunNative] = &runEntry{u: store.RunUpdate{Native: q.RunNative, Phase: "waiting", StartedAt: time.Now()}, madeUp: true}
		}
	}
	return true
}
