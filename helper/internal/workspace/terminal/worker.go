package terminal

import (
	"context"
	"errors"
	"github.com/gettogo/togo/helper/internal/harness"
	"strconv"
	"time"

	"github.com/gettogo/togo/helper/internal/harness/engine"
	"github.com/gettogo/togo/helper/internal/session"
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
	for {
		select {
		case <-ctx.Done():
			return
		case f := <-t.calls:
			f()
			continue
		case <-t.wake:
		case <-retry.C:
		}
		if wait := t.step(ctx); wait > 0 {
			retry.Reset(wait)
		}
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
	for ctx.Err() == nil {
		t.mu.Lock()
		evs := t.inbox
		t.inbox, t.inboxN = nil, 0
		t.mu.Unlock()
		for _, ev := range evs {
			t.handle(ctx, host, ev)
		}
		wait := t.adoptUnnamed(ctx, host)
		c := t.next()
		if c == nil {
			return wait
		}
		if err := t.write(ctx, st, host, c); err != nil {
			return t.opt.Retry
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
		for _, c := range t.convs {
			if c.session == ev.removed && c.availability != "ended" {
				c.availability, c.dirty = "ended", true
			}
		}
		delete(t.sessions, ev.removed)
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
	s.agent = p.Adapter
	if p.Conversation == "" {
		if c := t.convs[s.current]; c != nil && s.gen == p.Generation {
			c.apply(p, t.opt.Approval, t.opt.MaxPending, t.opt.Logf)
			return
		}
		if s.unnamedGen != p.Generation {
			s.unnamed = nil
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
			c.apply(u, t.opt.Approval, t.opt.MaxPending, t.opt.Logf)
		}
	}
	s.unnamed = nil
	c.apply(p, t.opt.Approval, t.opt.MaxPending, t.opt.Logf)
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
		c := t.moveTo(ctx, host, s, "", false, s.unnamedGen)
		for _, u := range s.unnamed {
			c.apply(u, t.opt.Approval, t.opt.MaxPending, t.opt.Logf)
		}
		s.unnamed = nil
	}
	return wait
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
// conversation, an agent that ended ends it, and an agent that runs again
// is a new process, so a new generation.
func (t *Terminal) sessionChanged(ctx context.Context, info session.Session) {
	s := t.sessionFor(info.ID)
	s.info, s.known = info, true
	ended := info.Status == "ended" || info.Status == "failed"
	was := s.inc
	if !ended && (s.ended || !s.inc.Known()) {
		s.inc = Incarnation{}
		t.identify(ctx, s)
	}
	s.ended = ended
	c := t.convs[s.current]
	if c == nil {
		return
	}
	if c.title != info.Name || c.cwd != info.Cwd {
		c.title, c.cwd, c.dirty = info.Name, info.Cwd, true
	}
	want := "online"
	if ended {
		want = "ended"
	}
	if c.availability != want {
		c.availability, c.dirty = want, true
	}
	if s.inc != was && s.inc.Known() {
		if g := generation(s.id, s.inc); g != c.gen {
			// The store ends the old process's runs and requests; what
			// this one does comes from its own records.
			c.gen, c.inc, c.dirty = g, s.inc, true
			c.runs, c.reqs = map[string]*runEntry{}, map[string]*reqEntry{}
		}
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
	case errors.Is(err, store.ErrInvalid):
		// A fault of this package: logged and skipped, never retried for ever.
		t.opt.Logf("terminal: %s: the store refused a reading: %v", c.session, err)
		commit()
		return nil
	}
	t.opt.Logf("terminal: %s: the store could not be written; trying again", c.session)
	return err
}
