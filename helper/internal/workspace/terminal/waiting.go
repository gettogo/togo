package terminal

import (
	"context"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/engine"
	"github.com/gettogo/togo/helper/internal/workspace/store"
)

// The requests open in the record follow one state, not single events:
// what the engine and the approval store say the session waits on now.
// Every event that could change it marks the session, and the worker
// reads the state again and brings the record in line before it writes.
// A missed event then costs nothing, and the binding and the store take
// their open requests from the same place.

// reconcile brings the open requests of a session's conversations in line
// with what it waits on now. Only a successful read closes anything: a
// session the engine cannot tell about keeps its open requests, and the
// binding says they cannot be answered for now.
func (t *Terminal) reconcile(ctx context.Context, host string, s *sessionState) {
	s.dirty = false
	if s.removed || t.opt.Waiting == nil {
		return
	}
	before := s.inc
	w, ok := t.opt.Waiting(s.id)
	if !ok {
		s.unknown = true
		return
	}
	if !s.ended {
		// A set read while the agent was replaced belongs to no one.
		t.reidentify(ctx, s)
		if before.Known() && s.inc != before {
			s.dirty = true
			return
		}
	}
	native := w.Conversation
	if s.current != "" && (w.Generation != s.gen || ConversationID(host, s.id, native) != s.current) {
		// The record has not caught up with the chat this set belongs to:
		// read again once it has.
		s.dirty = true
		return
	}
	if s.current == "" {
		if native != "" {
			// Named but nothing published yet: its batches come next.
			s.dirty = true
			return
		}
		// A live request appears at once, before the agent names its
		// conversation, in the session's own conversation.
		t.moveTo(ctx, host, s, "", false, w.Generation)
	}
	s.unknown = false
	c := t.convs[s.current]
	live := map[string]bool{}
	for _, q := range w.Requests {
		live[q.ID] = true
		t.keepOpen(c, s, q)
	}
	now := time.Now()
	for _, other := range t.convs {
		if other.session != s.id {
			continue
		}
		for id, e := range other.reqs {
			if e.closed || (other == c && live[id]) {
				delete(other.missing, id)
				continue
			}
			// The item that says how it ended is published just after the
			// approval store closes it: it gets a moment to arrive, so the
			// record says answered or expired rather than cancelled.
			since, seen := other.missing[id]
			switch {
			case !seen:
				other.missing[id] = now
				s.dirty = true
				t.soon(closeGrace)
			case now.Sub(since) >= closeGrace:
				delete(other.missing, id)
				other.closeRequest(id, "cancelled")
			default:
				s.dirty = true
				t.soon(closeGrace - now.Sub(since))
			}
		}
	}
}

// closeGrace is how long a request the session no longer waits on stays
// open in the record for the item that says how it ended.
const closeGrace = time.Second

// keepOpen makes sure a live request is open in c, on a run that is still
// going: the store cancels the requests of a run that ended, so a request
// that outlives its turn goes on a run of its own.
func (t *Terminal) keepOpen(c *conv, s *sessionState, q engine.WaitingRequest) {
	it := q.Item
	if run := c.runs[it.TurnID]; it.TurnID == "" || (run != nil && !run.u.EndedAt.IsZero()) {
		it.TurnID = "request:" + q.ID
	}
	var r request
	ok := false
	switch {
	case it.Kind == harness.KindQuestion:
		r, ok = questionRequest(it, c.cwd)
	case q.Approval != nil:
		r, ok = approvalRequest(it, *q.Approval, true, nil, c.cwd)
	}
	if !ok {
		return
	}
	r.updates = r.updates[:1] // live: open, whatever an old copy of the item says
	if e := c.reqs[q.ID]; e != nil && !e.closed && sameRequest(e.open, r.updates[0], it.TurnID) {
		return
	}
	run := c.setRequest(r, it, t.opt.Logf)
	m := messageOf(it, it.ID, q.ID)
	m.RunNative = run
	c.putMessage(m, t.opt.MaxPending, t.opt.Logf)
}

func sameRequest(a, b store.RequestUpdate, run string) bool {
	return a.RunNative == run && a.Question == b.Question && a.ExpiresAt == b.ExpiresAt && len(a.Choices) == len(b.Choices)
}

// closeRequest closes a request this process knows, with state, and the
// run made up for it.
func (c *conv) closeRequest(id, state string) {
	e := c.reqs[id]
	if e == nil || e.closed {
		return
	}
	closed := e.open
	closed.State = state
	e.updates, e.closed, e.dirty = []store.RequestUpdate{e.open, closed}, true, true
	if r := c.runs[e.open.RunNative]; r != nil && r.forRequest == id && r.u.EndedAt.IsZero() {
		r.u.Phase, r.u.EndedAt, r.dirty = "stopped", r.u.StartedAt, true
	}
}

// runEnded mirrors the store: the requests of a run that ended can no
// longer be answered, so the binding does not offer them either.
func (c *conv) runEnded(native string) {
	for id, e := range c.reqs {
		if !e.closed && e.open.RunNative == native {
			c.closeRequest(id, "cancelled")
		}
	}
}
