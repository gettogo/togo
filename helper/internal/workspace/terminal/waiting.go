package terminal

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/engine"
	"github.com/gettogo/togo/helper/internal/wire"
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
	if s.removed || (t.opt.Waiting == nil && t.opt.Pending == nil) {
		return
	}
	if !t.recoverOnce(ctx, s) {
		s.dirty = true
		t.soon(t.opt.Retry)
		return
	}
	before := s.inc
	var w engine.Waiting
	known := false
	if t.opt.Waiting != nil {
		w, known = t.opt.Waiting(s.id)
	}
	// The approval store is the truth about approvals, whether or not the
	// engine serves the session; questions only the engine knows.
	var pending []wire.Approval
	read := false
	if t.opt.Pending != nil {
		pending, read = t.opt.Pending(s.id)
	}
	if !known && s.current == "" && s.listed && !t.recorded(ctx, s) {
		// A session Togo manages whose agent runs, with nothing in the
		// record yet, appears at once, its history loading, before the
		// engine serves it. One the record holds is there already: which
		// of its conversations the chat shows is left to the agent's own
		// records (ids.go), as a guess now could start a second one.
		if t.describe(ctx, s); !s.ended {
			if c := t.moveTo(ctx, host, s, "", false, s.gen); c != nil {
				t.release(s, c)
			}
		}
	}
	if !known && !read {
		s.unknown = true
		t.holdQuestions(s)
		return
	}
	s.unknown = !known
	t.holdQuestions(s)
	if known {
		// The engine says which approvals are the same prompt as a
		// question it holds; that stays true while it cannot be read.
		s.linked = map[string]bool{}
		for _, id := range w.Linked {
			s.linked[id] = true
		}
	}
	// What is open in its own right: every approval the approval store
	// holds, except one that is a question's.
	var own []wire.Approval
	for _, a := range pending {
		if !s.linked[a.RequestID] {
			own = append(own, a)
		}
	}
	if !s.ended {
		// A set read while the agent was replaced belongs to no one.
		t.reidentify(ctx, s)
		if before.Known() && !s.inc.Same(before) {
			s.dirty = true
			return
		}
	}
	switch {
	case known && s.current != "" && (w.Generation != s.gen || !t.shows(s, w.Conversation)):
		// The record has not caught up with the chat this set belongs to:
		// read again once it has.
		s.dirty = true
		return
	case known && s.current == "" && w.Conversation != "":
		// Named, and nothing published in this process yet: a request
		// appears at once all the same, where the batches will go.
		if c := t.moveTo(ctx, host, s, w.Conversation, w.Named, w.Generation); c != nil {
			c.ahead = true
		}
	case s.current == "" && (known || len(own) > 0):
		// A live request appears at once, before the agent names its
		// conversation or when the engine does not serve the session, in
		// the session's own conversation, or in one of its own when which
		// conversation the chat is cannot be told yet.
		if c := t.moveTo(ctx, host, s, "", false, w.Generation); c != nil {
			t.release(s, c)
		} else if id := t.holding(s, w, own); id != "" {
			t.release(s, t.show(ctx, s, id, "", false, w.Generation))
		} else if len(w.Requests) > 0 || len(own) > 0 {
			// After a restart, before the records name the chat: the one
			// conversation the store had online, else one of its own.
			if c := t.showRecorded(ctx, s, w.Generation); c != nil {
				t.release(s, c)
			} else {
				t.place(ctx, host, s, w.Generation)
			}
		}
	}
	// With nothing live and no conversation shown yet, c is nil and only
	// closing is left to do: what an earlier process left open is closed
	// all the same once a source that knows says it is gone.
	c := t.convs[s.current]
	now := time.Now()
	live := map[string]bool{}
	for _, q := range w.Requests {
		live[q.ID] = true
		t.keepOpen(c, s, q)
	}
	for _, a := range own {
		if live[a.RequestID] {
			continue
		}
		a := a
		live[a.RequestID] = true
		at := a.CreatedAt
		if at.IsZero() {
			at = now
		}
		t.keepOpen(c, s, engine.WaitingRequest{ID: a.RequestID, Approval: &a, Item: harness.Item{ID: "approval-" + a.RequestID,
			Kind: harness.KindApproval, At: at, Approval: &harness.ApprovalBody{RequestID: a.RequestID}}})
	}
	for _, other := range t.convs {
		if other.session != s.id {
			continue
		}
		for id, e := range other.reqs {
			question := e.open.Action.Kind == "question"
			if e.closed || (other == c && live[id]) || (question && (!known || w.MissingQuestions)) || (!question && !known && !read) {
				// Open, or something that cannot be told about now: only a
				// successful read may close it. The engine knows questions;
				// approvals the approval store, and the engine through it.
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
				t.soon(t.opt.CloseGrace)
			case now.Sub(since) >= t.opt.CloseGrace:
				delete(other.missing, id)
				other.closeRequest(id, "cancelled")
			default:
				s.dirty = true
				t.soon(t.opt.CloseGrace - now.Sub(since))
			}
		}
	}
}

// knowRecorded takes in, once per session and before anything of it is
// handled, the conversations the record has online in it from before this
// process. Those with a recorded history are loading: what the agent
// wrote while no helper ran is not read yet. Which of them the chat shows
// is left to its records. A session removed or ended, or whose chat
// moved on, before that was known has them settled now, so none is left
// online, or complete, or loading with nobody to read it. It reports
// false when the store could not be read: the worker asks again soon.
func (t *Terminal) knowRecorded(ctx context.Context, s *sessionState) bool {
	if s.recordKnown {
		return true
	}
	rd, ok := t.store().(onlineReader)
	if !ok {
		s.recordKnown = true
		return true
	}
	online, err := rd.OnlineOf(ctx, s.id)
	if err != nil {
		t.soon(t.opt.Retry)
		return false
	}
	// Read again now: a session with nothing recorded appears only once
	// that is known (reconcile).
	s.recordKnown, s.online, s.dirty = true, online, true
	for _, o := range online {
		c := t.convs[o.ID]
		if c == nil {
			c = newConv(o.ID, s.id, "", t.feed)
			c.created, c.readBack = true, true
			t.convs[o.ID] = c
		}
		if c.stored == "" && c.session == s.id {
			c.stored = o.Generation
			t.recordedBefore(ctx, c)
		}
		if !c.readBack || c.session != s.id || o.History == "" {
			// A record that never said how far it was read says nothing now.
			continue
		}
		c.recorded, c.recordedReason = o.History, o.HistoryReason
		c.historyOnly, c.history, c.historyReason, c.dirty = true, engine.HistoryLoading, "", true
	}
	switch {
	case s.removed:
		t.removeConvs(s.id)
	case s.ended:
		t.endConvs(s.id)
	}
	t.leaveOwed(ctx, s)
	return true
}

// leaveOwed finishes a move away from what the record had online that
// came before the record could be read (leave).
func (t *Terminal) leaveOwed(ctx context.Context, s *sessionState) {
	if s.recordKnown && !s.left && !s.removed && s.current != "" {
		t.leave(ctx, s, s.current)
	}
}

// removeConvs ends the session's conversations for good: it was removed
// from Togo. Nothing more of their histories is read.
func (t *Terminal) removeConvs(session string) {
	for _, c := range t.convs {
		if c.session == session {
			c.endLoading()
			c.historyOnly = false
			c.closeOpen()
			if c.availability != "ended" {
				c.availability, c.dirty = "ended", true
			}
		}
	}
}

// endConvs settles the histories of an ended session still loading:
// nobody serves an ended session, so nobody would read them. What the
// engine still publishes of one counts all the same. Its conversations
// the record still had online end with it: nothing asked there can be
// answered any more.
func (t *Terminal) endConvs(session string) {
	for _, c := range t.convs {
		if c.session != session {
			continue
		}
		c.endLoading()
		if c.availability == "online" {
			c.historyOnly = false // its availability is written too
			c.closeOpen()
			c.availability, c.dirty = "ended", true
		}
	}
}

// recorded reports whether the store holds a conversation of the
// session, or cannot say yet.
func (t *Terminal) recorded(ctx context.Context, s *sessionState) bool {
	st := t.store()
	rd, ok := st.(interface {
		NativeOf(ctx context.Context, id string) (string, error)
	})
	if !ok {
		return false
	}
	if !s.recordKnown {
		return true
	}
	if _, err := rd.NativeOf(ctx, ConversationID(st.HostID(), s.id, "")); !errors.Is(err, store.ErrNotFound) {
		return true
	}
	return len(t.stillOnline(s)) > 0
}

// stillOnline is what the record had online in the session when this
// process took it in (knowRecorded), less the conversations another
// session has taken up since: those are that session's now, and nothing
// done for this one may count or change them.
func (t *Terminal) stillOnline(s *sessionState) []store.Online {
	var out []store.Online
	for _, o := range s.online {
		if c := t.convs[o.ID]; c == nil || c.session == s.id {
			out = append(out, o)
		}
	}
	return out
}

// holdQuestions publishes the open questions of a session whose waiting
// set cannot be read as the binding treats them: not answered from here
// until it can. keepOpen offers them again.
func (t *Terminal) holdQuestions(s *sessionState) {
	if !s.unknown {
		return
	}
	for _, c := range t.convs {
		if c.session != s.id {
			continue
		}
		for _, e := range c.reqs {
			if e.closed || e.open.Action.Kind != "question" || e.open.ResponseMode != "live" {
				continue
			}
			e.open.ResponseMode, e.open.Unanswerable = terminalOnly, unsure
			e.updates, e.dirty = []store.RequestUpdate{e.open}, true
		}
	}
}

// keepOpen makes sure a live request is open in c, on a run that is still
// going: the store cancels the requests of a run that ended, so a request
// that outlives its turn goes on a run of its own.
func (t *Terminal) keepOpen(c *conv, s *sessionState, q engine.WaitingRequest) {
	it := q.Item
	move := false
	if e := c.reqs[q.ID]; e != nil && !e.closed {
		// Open already: it stays on its run unless that run ended.
		it.TurnID = e.open.RunNative
		if run := c.runs[it.TurnID]; run != nil && !run.u.EndedAt.IsZero() {
			it.TurnID, move = store.MadeUpRun(q.ID), true
		}
	} else if run := c.runs[it.TurnID]; it.TurnID == "" || (run != nil && !run.u.EndedAt.IsZero()) {
		it.TurnID = store.MadeUpRun(q.ID)
	}
	var r request
	ok := false
	switch {
	case it.Kind == harness.KindQuestion:
		r, ok = keysRequest(c.agent, it, c.cwd)
	case q.Approval != nil:
		r, ok = approvalRequest(it, *q.Approval, true, nil, c.cwd)
	}
	if !ok || c.fence.has(r.updates[0]) || c.fence.hasRun(q.Item.TurnID) {
		return // a fenced one was asked before the session was restored
	}
	r.updates = r.updates[:1] // live: open, whatever an old copy of the item says
	if open := &r.updates[0]; r.route != nil && it.Question != nil &&
		(it.Question.Answerable == nil || *it.Question.Answerable) && FormAvailable(q.FormAdapter, r.route) {
		open.ResponseMode, r.unanswerable = "live", ""
	}
	r.move = move
	if e := c.reqs[q.ID]; e != nil && !e.closed && sameRequest(e.open, r.updates[0], it.TurnID) && c.unanswerable[q.ID] == r.unanswerable &&
		e.open.Unanswerable == r.unanswerable {
		return
	}
	run := c.setRequest(r, it, t.opt.Logf)
	m := messageOf(it, it.ID, q.ID)
	m.RunNative = run
	c.putMessage(m, t.opt.MaxPending, t.opt.Logf)
}

// sameRequest reports whether a live request asks what the record holds:
// a renewal may keep the number of choices and change what they are.
func sameRequest(a, b store.RequestUpdate, run string) bool {
	return a.Occurrence == b.Occurrence && a.RunNative == run && a.Question == b.Question && a.ExpiresAt == b.ExpiresAt && a.ResponseMode == b.ResponseMode &&
		reflect.DeepEqual(a.Action, b.Action) && reflect.DeepEqual(a.Choices, b.Choices) && reflect.DeepEqual(a.Form, b.Form) && slices.Equal(a.Picks, b.Picks)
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
	c.events++
	if r := c.runs[e.open.RunNative]; r != nil && r.madeUp && r.u.EndedAt.IsZero() && !c.openOn(e.open.RunNative, "") {
		r.u.Phase, r.u.EndedAt, r.dirty = "stopped", r.u.StartedAt, true
	}
	if r := c.runs[e.open.RunNative]; r != nil && r.held != nil && !c.openOn(e.open.RunNative, "") {
		r.u, r.held, r.dirty = *r.held, nil, true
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

// shows reports whether the session's current conversation is the one the
// chat names (or, unnamed, the one it shows without a name, or the one
// shown from the record until the chat is named).
func (t *Terminal) shows(s *sessionState, native string) bool {
	c := t.convs[s.current]
	return c != nil && (c.native == native || native == "" && c.fromRecord)
}

// recordRead says what the record had online in the session was taken in
// (knowRecorded), or the session is not one this process knows.
func (t *Terminal) recordRead(session string) bool {
	s := t.sessions[session]
	return s == nil || s.recordKnown
}
