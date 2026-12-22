package terminal

import (
	"context"
	"errors"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/engine"
	"github.com/gettogo/togo/helper/internal/session"
	"github.com/gettogo/togo/helper/internal/wire"
	"github.com/gettogo/togo/helper/internal/workspace/store"
)

type sessionState struct {
	id     string
	info   session.Session
	known  bool
	inc    Incarnation
	incErr string
	// pid is the pane's pid the last failed look saw; looking, that a
	// look runs off the worker (lookAgain); backedOff, that its retries
	// ran out and the tick looks next; relaunches counts the agent's starts
	// in the pane, so a look begun before one answers for nothing.
	pid                int
	looking, backedOff bool
	relaunches         int
	// lookMu lets one look for the process run at a time, on the worker or
	// off it.
	lookMu  sync.Mutex
	agent   string
	current string // the conversation the terminal shows
	gen     uint64 // the engine's count of start-overs for it
	ended   bool
	// removed: the session was removed from Togo and takes nothing more,
	// unless a later start of its id comes back (revive.go). run is the
	// start held (session.Session.Run).
	removed bool
	run     int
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
	// what the record had online in it was taken in (knowRecorded), and
	// online is that list.
	listed, recordKnown bool
	online              []store.Online
	project             projectBinding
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
		case <-t.projectChanges():
			t.projectRevision++
		case <-t.wake:
		case <-retry.C:
		case <-tick.C:
			// Refresh every session even if no event said it changed.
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

// listSessions marks all sessions, including newly managed ones, for refresh.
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
		if s.project.retry {
			s.project = projectBinding{}
		}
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
	// Reconcile once per step or new event, never per history page.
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
				// Listed with nothing handled yet, or not readable before;
				// a move away from the record that is still owed.
				t.knowRecorded(ctx, s)
				t.leaveOwed(ctx, s)
				t.settleRevived(ctx, s)
				if s.dirty {
					t.reconcile(ctx, host, s)
				}
				t.refreshProject(ctx, st, s)
			}
			for _, c := range t.convs {
				t.checkWaiting(c)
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
			// Only this conversation waits; every other one goes on.
			c.retryAt = time.Now().Add(t.opt.Retry)
			t.soon(t.opt.Retry)
			continue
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
			t.relaunched(ctx, s)
		}
	case ev.removed != "":
		t.remove(t.sessionFor(ev.removed), ev.removedRun)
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
		s = &sessionState{id: id, names: map[string]string{}}
		t.sessions[id] = s
	}
	return s
}

func (t *Terminal) published(ctx context.Context, host string, p engine.Published, lost int) {
	s := t.batchStart(ctx, p)
	if s == nil || s.removed {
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
	if cur := t.convs[s.current]; cur != nil && cur.fromRecord && p.Conversation == "" && len(p.Items) > 0 {
		// Entries of a chat not named yet wait for its name: shown from the
		// record, the conversation may be another chat's.
		t.hold(ctx, host, s, heldBatch{p, lost})
		return
	}
	c := t.moveTo(ctx, host, s, p.Conversation, p.Named, p.Generation)
	if c == nil {
		t.hold(ctx, host, s, heldBatch{p, lost})
		return
	}
	if p.Conversation != "" {
		c.ahead, c.fromRecord = false, false // its own batches have caught up
	}
	t.release(s, c)
	c.lose(lost)
	c.apply(p, t, t.opt.MaxPending, t.opt.Logf)
	t.settleRevived(ctx, s)
}

// describe learns the session's folder, name and agent process once.
func (t *Terminal) describe(ctx context.Context, s *sessionState) {
	if !s.known && t.opt.Resolve != nil {
		if info, err := t.opt.Resolve(ctx, s.id); err == nil {
			s.info, s.known = info, true
			s.run = info.Run
			s.ended = info.Status == "ended" || info.Status == "failed"
		}
	}
	if !s.inc.Known() && !s.ended {
		t.identify(ctx, s)
	}
}

// sessionChanged follows the hub: a renamed session renames its
// conversation and an agent that ended ends it. Whatever the hub says, the
// pane's process is looked up again: a relaunch respawns the pane without
// saying the agent ended.
func (t *Terminal) sessionChanged(ctx context.Context, info session.Session) {
	s := t.sessionFor(info.ID)
	if !t.taken(info) {
		return
	}
	s = t.takeStart(ctx, s, info.Run)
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
	if c.title != info.Name || c.given != info.Named || c.cwd != info.Cwd {
		c.title, c.given, c.cwd, c.dirty = info.Name, info.Named, info.Cwd, true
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

// next picks the conversation to write: one with a request first, then
// each in turn, so a long import never holds up another conversation.
// A conversation whose write failed waits only for its own retry: the
// store keeps a session to one conversation online whatever the order.
// Nothing of a session is written before what its record had online is
// known: an arrival takes that offline, and what leaving settles of it
// (leave) is decided from what the record held.
func (t *Terminal) next() *conv {
	var pick *conv
	now := time.Now()
	for _, c := range t.convs {
		if t.caughtUp(c) || now.Before(c.retryAt) || !t.recordRead(c.session) {
			continue
		}
		if c.hasRequests() && !t.held(c) {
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
	u := store.ConversationUpdate{ProjectID: projectID(host, c.cwd), Agent: c.agent, Route: "terminal",
		Generation: c.gen, Availability: c.availability, SessionID: c.session, Status: c.status, Actions: t.offers(ctx, c)}
	u.Title, u.TitleFrom = c.titled()
	u.TitleDropped = c.titleGone
	u.Subject, u.SubjectFirst = c.subject, c.history == engine.HistoryComplete && !c.tail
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
	u.Adopts = c.adopts
	if c.historyOnly {
		// Recorded by an earlier process and not placed yet: only how far
		// its history is read is said of it (knowRecorded).
		u = store.ConversationUpdate{}
	}
	if c.native != "" && !c.nameSent {
		u.Native = c.native
		c.dirty = true
	}
	r, commit := t.reading(c, u)
	var used string
	r.Routed = &used
	err := st.RecordReading(ctx, r)
	switch {
	case err == nil:
		commit()
		if r.Conversation != nil {
			c.offered = u.Actions
			if u.Generation != "" {
				c.stored, c.adopts = u.Generation, "" // adopted, when asked
			}
		}
		if r.Conversation != nil && u.Native != "" {
			c.nameSent = true
		}
		t.changedFiles(st, used, c.cwd, u, r)
		t.followMerge(ctx, c, used)
		t.refreshProject(ctx, st, t.sessions[c.session])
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
