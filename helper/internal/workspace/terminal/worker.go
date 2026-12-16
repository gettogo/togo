package terminal

import (
	"context"
	"errors"
	"github.com/gettogo/togo/helper/internal/harness"
	"strconv"
	"time"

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
	// restoring: the engine was reading the session's past again;
	// recovered: the requests the last helper left open were read back.
	restoring, recovered bool
	// unnamed holds what was published before the agent named its
	// conversation: it belongs to the first one it names.
	unnamed      []engine.Published
	unnamedGen   uint64
	unnamedSince time.Time
	// desc is the engine's last description of the session, asked for off
	// the worker; it says what the conversation can offer.
	desc             harness.Descriptor
	described        bool
	describing       bool
	describedAt      time.Time
	describedVersion string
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
				t.sessionFor(id)
			}
		}
	}
	for _, s := range t.sessions {
		s.dirty = true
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
		evs := t.inbox
		t.inbox, t.inboxN = nil, 0
		t.mu.Unlock()
		for _, ev := range evs {
			t.handle(ctx, host, ev)
		}
		t.logLost()
		t.soon(t.adoptUnnamed(ctx, host))
		if read || len(evs) > 0 {
			for _, s := range t.sessions {
				if s.dirty {
					t.reconcile(ctx, host, s)
				}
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
	switch {
	case ev.pub != nil:
		t.published(ctx, host, *ev.pub)
	case ev.session != nil:
		t.sessionChanged(ctx, *ev.session)
	case ev.removed != "":
		s := t.sessionFor(ev.removed)
		s.removed, s.unnamed = true, nil
		for _, c := range t.convs {
			if c.session == ev.removed {
				c.closeOpen()
				if c.availability != "ended" {
					c.availability, c.dirty = "ended", true
				}
			}
		}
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

func (t *Terminal) sessionFor(id string) *sessionState {
	s := t.sessions[id]
	if s == nil {
		s = &sessionState{id: id}
		t.sessions[id] = s
	}
	return s
}

func (t *Terminal) published(ctx context.Context, host string, p engine.Published) {
	s := t.sessionFor(p.Session)
	if s.removed {
		return
	}
	s.agent, s.dirty = p.Adapter, true
	if (p.Restoring && !s.restoring) || (s.current != "" && p.Generation != s.gen) {
		// The engine started the session's run again: it may be another
		// process.
		t.reidentify(ctx, s)
	}
	s.restoring = p.Restoring
	if p.Conversation == "" {
		if c := t.convs[s.current]; c != nil && s.gen == p.Generation {
			c.apply(p, t.lookup, t.opt.MaxPending, t.opt.Logf)
			return
		}
		if len(s.unnamed) > 0 && s.unnamedGen != p.Generation {
			// The chat started over before the agent named the last
			// conversation: what it showed goes to the session's own.
			t.adopt(ctx, host, s)
		}
		if len(s.unnamed) == 0 {
			s.unnamedSince = time.Now()
		}
		s.unnamed, s.unnamedGen = append(s.unnamed, p), p.Generation
		return
	}
	c := t.moveTo(ctx, host, s, p.Conversation, p.Named, p.Generation)
	if len(s.unnamed) > 0 && s.unnamedGen == p.Generation {
		for _, u := range s.unnamed {
			c.apply(u, t.lookup, t.opt.MaxPending, t.opt.Logf)
		}
	}
	s.unnamed = nil
	c.apply(p, t.lookup, t.opt.MaxPending, t.opt.Logf)
}

// adoptUnnamed gives what an agent published without naming a
// conversation to the session's own conversation once it has waited long
// enough: some agents never name one.
func (t *Terminal) adoptUnnamed(ctx context.Context, host string) time.Duration {
	var wait time.Duration
	for _, s := range t.sessions {
		if len(s.unnamed) == 0 {
			continue
		}
		left := t.opt.Unnamed - time.Since(s.unnamedSince)
		if left > 0 {
			if wait == 0 || left < wait {
				wait = left
			}
			continue
		}
		t.adopt(ctx, host, s)
	}
	return wait
}

// adopt gives what was published before the agent named a conversation to
// the session's own conversation.
func (t *Terminal) adopt(ctx context.Context, host string, s *sessionState) {
	c := t.moveTo(ctx, host, s, "", false, s.unnamedGen)
	for _, u := range s.unnamed {
		c.apply(u, t.lookup, t.opt.MaxPending, t.opt.Logf)
	}
	s.unnamed = nil
}

// moveTo makes native the conversation the session's terminal shows. The
// one it showed before keeps its history and goes offline: the terminal
// shows another, so its open requests can no longer be answered there.
func (t *Terminal) moveTo(ctx context.Context, host string, s *sessionState, native string, named bool, gen uint64) *conv {
	id := ConversationID(host, s.id, native)
	s.gen = gen
	if s.current == id {
		return t.convs[id]
	}
	if old := t.convs[s.current]; old != nil {
		old.closeOpen()
		if old.availability == "online" {
			old.availability, old.dirty = "offline", true
		}
	}
	s.current = id
	t.describe(ctx, s)
	c := t.convs[id]
	if c == nil {
		c = newConv(id, s.id, native, t.feed)
		t.convs[id] = c
	}
	c.named, c.dirty = named, true
	c.agent = s.agent
	if s.known && s.info.Agent != "" {
		c.agent = s.info.Agent
	}
	c.cwd, c.title, c.inc = s.info.Cwd, s.info.Name, s.inc
	c.gen = generation(s.id, s.inc)
	c.availability = "online"
	if s.ended {
		c.availability = "ended"
	}
	return c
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
		want = "ended"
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
	if u.Agent == "" {
		u.Agent = "terminal"
	}
	if !c.inc.Known() && !c.unidentified {
		// A process not identified yet is not a new generation: the stored
		// one stays, and nothing of it is ended for a lookup that failed.
		u.Generation = ""
	}
	r, commit := c.reading(t.opt.Page, u)
	err := st.RecordReading(ctx, r)
	switch {
	case err == nil:
		commit()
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
func (t *Terminal) lookup(session, id string) (wire.Approval, bool) {
	if t.opt.Approval != nil {
		if a, ok := t.opt.Approval(session, id); ok {
			return a, true
		}
	}
	a, ok := t.opened[id]
	return a, ok
}
