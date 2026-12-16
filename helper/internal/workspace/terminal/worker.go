package terminal

import (
	"context"
	"errors"
	"path/filepath"
	"strconv"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/engine"
	"github.com/gettogo/togo/helper/internal/session"
	"github.com/gettogo/togo/helper/internal/wire"
	"github.com/gettogo/togo/helper/internal/workspace/store"
)

// sessionState is what the worker knows of one Togo session.
type sessionState struct {
	id      string
	info    session.Session
	known   bool
	inc     Incarnation
	incErr  string
	agent   string
	current string // the conversation the terminal shows
	gen     uint64 // the engine's count of start-overs for it
	ended   bool
	// removed is final: a session removed from Togo takes nothing more.
	removed bool
	// dirty: something may have changed what the session waits on;
	// unknown: the last read could not tell.
	dirty, unknown bool
	// linked are the approvals that are the same prompt as a question, as
	// the engine last said or the store recorded.
	linked map[string]bool
	// restoring: the engine was reading the session's past again;
	// recovered: the requests the last helper left open were read back.
	restoring, recovered bool
	// names are the conversations found for the agent's names; namedFirst
	// is set once the session's first conversation took a name.
	names      map[string]string
	namedFirst bool
	// held are batches of a chat not yet placed in a conversation (see
	// unplaced in ids.go).
	held []heldBatch
	// left: what an earlier process recorded as shown was settled (leave).
	left bool
	// desc is the engine's last description of the session, asked for off
	// the worker; it says what the conversation can offer.
	desc             harness.Descriptor
	described        bool
	describing       bool
	describedVersion string
	// listed: Togo manages the session (Options.Sessions); recordKnown:
	// what the record had online in it was taken in (knowRecorded).
	listed, recordKnown bool
}

func (t *Terminal) run(ctx context.Context) {
	defer close(t.done)
	retry := time.NewTimer(time.Hour)
	retry.Stop()
	tick := time.NewTicker(t.opt.Tick)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case f := <-t.calls:
			f()
			continue
		case <-t.wake:
		case <-retry.C:
		case <-tick.C:
			// A safety net: what every session waits on is read again,
			// whether or not an event said it changed.
			t.listed = false
		}
		if !t.listed {
			t.listSessions(ctx)
		}
		t.wait = 0
		if wait := t.step(ctx); wait > 0 {
			retry.Reset(wait)
		}
	}
}

// listSessions marks every session to be read again, the ones Togo
// manages now included. Worker only.
func (t *Terminal) listSessions(ctx context.Context) {
	t.mu.Lock()
	attached := t.st != nil
	t.mu.Unlock()
	if !attached {
		return
	}
	t.listed = true
	if t.opt.Sessions != nil {
		if ids, err := t.opt.Sessions(ctx); err == nil {
			for _, id := range ids {
				t.sessionFor(id).listed = true
			}
		}
	}
	for _, s := range t.sessions {
		s.dirty = true
		if c := t.convs[s.current]; c != nil {
			t.refreshDescription(ctx, s, c.version, true)
		}
	}
}

// soon asks the worker to look again within d. Worker only.
func (t *Terminal) soon(d time.Duration) {
	if d > 0 && (t.wait == 0 || d < t.wait) {
		t.wait = d
	}
}

// ask runs f on the worker, between two readings.
func (t *Terminal) ask(ctx context.Context, f func()) error {
	select {
	case t.calls <- f:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-t.done:
		return errStopped
	}
}

// step takes in what arrived and writes until nothing is left. It returns
// how long to wait before trying again, or 0.
func (t *Terminal) step(ctx context.Context) time.Duration {
	t.mu.Lock()
	st := t.st
	t.mu.Unlock()
	if st == nil {
		return 0
	}
	host := st.HostID()
	// What sessions wait on is read once a step and again only after new
	// events, not for every page a long import writes.
	read := true
	for ctx.Err() == nil {
		t.mu.Lock()
		if t.st != st {
			// The store was taken away or replaced: what arrived waits for
			// the next one, and counts as not written meanwhile.
			t.mu.Unlock()
			return 0
		}
		evs := t.inbox
		t.inbox, t.inboxN = nil, 0
		for _, ev := range evs {
			if ev.pub != nil && len(ev.pub.Items) > 0 {
				t.waiting[ev.pub.Session] += len(ev.pub.Items)
			}
		}
		t.mu.Unlock()
		for _, ev := range evs {
			t.handle(ctx, host, ev)
		}
		if len(evs) > 0 {
			t.noteBacklog()
		}
		t.logLost()
		if read || len(evs) > 0 {
			for _, s := range t.sessions {
				// Listed with nothing handled yet, or not readable before.
				t.knowRecorded(ctx, s)
				if s.dirty {
					t.reconcile(ctx, host, s)
				}
			}
			for _, c := range t.convs {
				t.checkOffers(c)
			}
			read = false
		}
		if len(evs) > 0 {
			t.announce()
		}
		c := t.next()
		if c == nil {
			return t.wait
		}
		if err := t.write(ctx, st, host, c); err != nil {
			return t.opt.Retry
		}
		t.noteBacklog()
		if c.idle() {
			// Caught up: its binding may be ready now.
			t.announce()
		}
		// Bind is answered between readings, never after a whole import.
		select {
		case f := <-t.calls:
			f()
		default:
		}
	}
	return 0
}

func (t *Terminal) handle(ctx context.Context, host string, ev event) {
	// What the record had online in the session is known before anything
	// of it is handled; one that cannot be read yet is settled once it can.
	for _, id := range []string{ev.removed, ev.relaunched} {
		if id != "" {
			t.knowRecorded(ctx, t.sessionFor(id))
		}
	}
	if ev.pub != nil {
		t.knowRecorded(ctx, t.sessionFor(ev.pub.Session))
	}
	if ev.session != nil {
		t.knowRecorded(ctx, t.sessionFor(ev.session.ID))
	}
	switch {
	case ev.pub != nil:
		t.published(ctx, host, *ev.pub, ev.lost)
	case ev.session != nil:
		t.sessionChanged(ctx, *ev.session)
	case ev.relaunched != "":
		if s := t.sessions[ev.relaunched]; s != nil && !s.removed {
			t.reidentify(ctx, s)
		}
	case ev.removed != "":
		s := t.sessionFor(ev.removed)
		s.removed = true
		t.removeConvs(ev.removed)
	case ev.approvals:
		if a := ev.opened; a != nil {
			// Bounded: an approval only needs it until it closes.
			if len(t.opened) >= keepOpened {
				clear(t.opened)
			}
			t.opened[a.RequestID] = *a
		}
		// The approval store opened, renewed or closed something; a close
		// may not name its session. A session never seen before is one the
		// engine may not serve: its approvals count all the same.
		if ev.approvalSession != "" {
			t.sessionFor(ev.approvalSession)
		}
		for _, s := range t.sessions {
			if ev.approvalSession == "" || ev.approvalSession == s.id {
				s.dirty = true
			}
		}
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

func (t *Terminal) sessionFor(id string) *sessionState {
	s := t.sessions[id]
	if s == nil {
		s = &sessionState{id: id, names: map[string]string{}}
		t.sessions[id] = s
	}
	return s
}

func (t *Terminal) published(ctx context.Context, host string, p engine.Published, lost int) {
	s := t.sessionFor(p.Session)
	if s.removed {
		return
	}
	s.agent, s.dirty = p.Adapter, true
	if c := t.convs[s.current]; c != nil && p.Conversation == "" && len(p.Items) == 0 && p.Status == nil {
		// Only how far the history is read, before the agent's records
		// named a conversation (a restart reads them again): it is said
		// of the one the session shows, which it does not move from.
		c.lose(lost)
		c.apply(p, t, t.opt.MaxPending, t.opt.Logf)
		return
	}
	if (p.Restoring && !s.restoring) || (s.current != "" && p.Generation != s.gen) {
		// The engine started the session's run again: it may be another
		// process.
		t.reidentify(ctx, s)
	}
	s.restoring = p.Restoring
	c := t.moveTo(ctx, host, s, p.Conversation, p.Named, p.Generation)
	if c == nil {
		t.hold(ctx, host, s, heldBatch{p, lost})
		return
	}
	t.release(s, c)
	c.lose(lost)
	c.apply(p, t, t.opt.MaxPending, t.opt.Logf)
}

// describe learns the session's folder, name and agent process once.
func (t *Terminal) describe(ctx context.Context, s *sessionState) {
	if !s.known && t.opt.Resolve != nil {
		if info, err := t.opt.Resolve(ctx, s.id); err == nil {
			s.info, s.known = info, true
			s.ended = info.Status == "ended" || info.Status == "failed"
		}
	}
	if !s.inc.Known() && !s.ended {
		t.identify(ctx, s)
	}
}

func (t *Terminal) identify(ctx context.Context, s *sessionState) {
	if t.opt.Incarnation == nil {
		s.incErr = "the agent's process is not looked up here"
		return
	}
	inc, err := t.opt.Incarnation(ctx, s.id)
	switch {
	case err != nil:
		s.incErr = "the agent's process could not be found"
	case !inc.Known():
		s.incErr = "the agent's process could not be identified"
	default:
		s.inc, s.incErr = inc, ""
	}
}

// sessionChanged follows the hub: a renamed session renames its
// conversation and an agent that ended ends it. Whatever the hub says, the
// pane's process is looked up again: a relaunch respawns the pane without
// saying the agent ended.
func (t *Terminal) sessionChanged(ctx context.Context, info session.Session) {
	s := t.sessionFor(info.ID)
	if s.removed {
		return
	}
	s.info, s.known, s.dirty = info, true, true
	s.ended = info.Status == "ended" || info.Status == "failed"
	if !s.ended {
		t.reidentify(ctx, s)
	} else {
		t.endConvs(s.id)
	}
	c := t.convs[s.current]
	if c == nil {
		return
	}
	if c.title != info.Name || c.cwd != info.Cwd {
		c.title, c.cwd, c.dirty = info.Name, info.Cwd, true
	}
	want := "online"
	if s.ended {
		// Nothing the ended agent asked can be answered any more.
		want = "ended"
		c.closeOpen()
	}
	if c.availability != want {
		c.availability, c.dirty = want, true
	}
}

// reidentify looks the pane's process up again. Another process is a new
// generation: the store ends the old one's runs and requests, and what
// this one does comes from its own records.
func (t *Terminal) reidentify(ctx context.Context, s *sessionState) {
	t.identify(ctx, s)
	c := t.convs[s.current]
	if c == nil || !s.inc.Known() || s.inc == c.inc {
		return
	}
	if g := generation(s.id, s.inc); g != c.gen {
		c.gen, c.inc, c.dirty = g, s.inc, true
		c.newGeneration(time.Now())
		s.dirty = true
	} else {
		c.inc = s.inc
	}
}

// next picks the conversation to write: one with a request first, then
// each in turn, so a long import never holds up another conversation.
func (t *Terminal) next() *conv {
	var pick *conv
	for _, c := range t.convs {
		if c.idle() {
			continue
		}
		if c.hasRequests() {
			return c
		}
		if pick == nil || c.turn < pick.turn {
			pick = c
		}
	}
	if pick != nil {
		t.turns++
		pick.turn = t.turns
	}
	return pick
}

func (t *Terminal) write(ctx context.Context, st Store, host string, c *conv) error {
	t.resume(ctx, st, c)
	u := store.ConversationUpdate{ProjectID: projectID(host, c.cwd), Title: c.title, Agent: c.agent, Route: "terminal",
		Generation: c.gen, Availability: c.availability, SessionID: c.session, Status: c.status, Actions: t.offers(ctx, c)}
	// Only the helper's session directory can name a project.
	if filepath.IsAbs(c.cwd) {
		u.ProjectName = filepath.Base(c.cwd)
	}
	if u.Agent == "" {
		u.Agent = "terminal"
	}
	if !c.inc.Known() && !c.unidentified {
		// A process not identified yet is not a new generation: the stored
		// one stays, and nothing of it is ended for a lookup that failed.
		u.Generation = ""
	}
	if c.historyOnly {
		// Recorded by an earlier process and not placed yet: only how far
		// its history is read is said of it (knowRecorded).
		u = store.ConversationUpdate{}
	}
	if c.native != "" && !c.nameSent {
		u.Native = c.native
		c.dirty = true
	}
	r, commit := c.reading(t.opt.Page, u)
	err := st.RecordReading(ctx, r)
	switch {
	case err == nil:
		commit()
		if r.Conversation != nil {
			c.offered = u.Actions
		}
		if r.Conversation != nil && u.Native != "" {
			c.nameSent = true
			t.followMerge(ctx, st, c)
		}
		return nil
	case errors.Is(err, store.ErrStaleReading):
		// The store's position is not ours: a commit whose answer was lost.
		// A feed of its own starts again from 0; entries keep their places
		// because each is keyed by the agent's own id.
		t.restarts++
		c.feed, c.pos, c.replaces = t.feed+"."+strconv.Itoa(t.restarts), 0, ""
		t.opt.Logf("terminal: %s: the store's reading position differs; reading again under a new source", c.session)
		return nil
	case errors.Is(err, store.ErrInvalid) && r.Conversation != nil && u.Generation == "":
		// A conversation the store does not hold yet needs a generation:
		// it starts under the unidentified one.
		c.unidentified = true
		return nil
	case errors.Is(err, store.ErrInvalid):
		// A fault of this package: logged and skipped, never retried for ever.
		t.opt.Logf("terminal: %s: the store refused a reading: %v", c.session, err)
		commit()
		return nil
	}
	t.opt.Logf("terminal: %s: the store could not be written; trying again", c.session)
	return err
}

// keepOpened bounds the approvals remembered from their opening.
const keepOpened = 1024

// lookup is what an approval asks: from the approval store while it is
// pending, else as it asked when it opened, so one that opened and closed
// before it was read as pending is still recorded with how it ended.
// ended is how an approval Togo answered ended, as the approval store kept it.
func (t *Terminal) ended(id string) (decision, choice string) {
	if t.opt.Ended == nil {
		return "", ""
	}
	return t.opt.Ended(id)
}

func (t *Terminal) lookup(session, id string) (wire.Approval, bool) {
	if t.opt.Approval != nil {
		if a, ok := t.opt.Approval(session, id); ok {
			return a, true
		}
	}
	a, ok := t.opened[id]
	return a, ok
}
