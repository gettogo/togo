package terminal

import (
	"strconv"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/engine"
	"github.com/gettogo/togo/helper/internal/wire"
	"github.com/gettogo/togo/helper/internal/workspace/store"
)

// conv is what this process knows of one conversation and has yet to
// write. Only the worker touches it.
type conv struct {
	id, session, native string
	// named: the agent named the conversation itself, not only its session.
	named          bool
	agent, version string
	cwd, title     string
	inc            Incarnation
	gen            string
	availability   string
	status         *harness.StatusBlock
	// created: this process told the store of the conversation; dirty:
	// what it knows of it changed since.
	created, dirty bool

	order   []string
	pending map[string]store.SourceMessage
	runs    map[string]*runEntry
	reqs    map[string]*reqEntry
	// unanswerable says, by request, why a person cannot answer it here.
	unanswerable map[string]string
	dropped      int

	// The source the readings come from: the engine's chat for this
	// conversation, read by this process. A replay of the agent's records
	// (a file cut or replaced) is a new identity that replaces the last.
	feed, identity, replaces string
	pos                      int64
	replays                  int
	restoring                bool
	// resumed: the store's current source was looked up in this process.
	// reread: the agent's records were read again from their start in this
	// process, which a later first write must not take for new input.
	resumed, reread bool
	// turn is when the worker last wrote it, for taking turns.
	turn uint64
}

type runEntry struct {
	u     store.RunUpdate
	dirty bool
	// forRequest: made up to carry a request that came without a run; it
	// ends when the request closes.
	forRequest string
}

type reqEntry struct {
	open    store.RequestUpdate
	updates []store.RequestUpdate
	closed  bool
	dirty   bool
}

// keepRuns bounds the runs remembered after they ended and were written.
const keepRuns = 256

func newConv(id, session, native, feed string) *conv {
	return &conv{id: id, session: session, native: native, feed: feed, identity: native + "#0",
		pending: map[string]store.SourceMessage{}, runs: map[string]*runEntry{}, reqs: map[string]*reqEntry{},
		unanswerable: map[string]string{}, availability: "online"}
}

// approvalLookup returns what the approval store holds for a request.
type approvalLookup func(session, requestID string) (wire.Approval, bool)

// apply takes in one published batch. logf reports a request that came
// without the run it belongs to.
func (c *conv) apply(p engine.Published, lookup approvalLookup, max int, logf func(string, ...any)) {
	if p.Restoring && !c.restoring && c.pos > 0 {
		// The agent's records are read again from their start: a new
		// identity, so nothing written under the old one is credited to it.
		c.replays++
		c.replaces, c.identity, c.pos = c.identity, c.native+"#"+strconv.Itoa(c.replays), 0
	}
	c.restoring = p.Restoring
	c.reread = c.reread || p.Restoring
	if p.Status != nil {
		st := *p.Status
		c.status, c.dirty = &st, true
	}
	if p.Version != "" && p.Version != c.version {
		c.version = p.Version
	}
	for _, it := range p.Items {
		if u, ok := runOf(it); ok {
			c.setRun(u)
			continue
		}
		key := it.ID
		if n := p.Native[it.ID]; n != "" {
			key = n
		}
		switch {
		case it.Kind == harness.KindApproval && it.Approval != nil:
			if it.Approval.Owner != "" {
				continue // its question item is this same prompt
			}
			a, known := wire.Approval{}, false
			if lookup != nil {
				a, known = lookup(c.session, it.Approval.RequestID)
			}
			var prior *store.RequestUpdate
			if e := c.reqs[it.Approval.RequestID]; e != nil {
				prior = &e.open
			}
			r, ok := approvalRequest(it, a, known, prior, c.cwd)
			if !ok {
				if it.Approval.Resolved == "" {
					c.putMessage(noteOf(it, key, a, known), max, logf)
				}
				// A closed approval nothing is known of any more is left as
				// the store has it, never made into a note.
				continue
			}
			run := c.setRequest(r, it, logf)
			m := messageOf(it, key, r.updates[0].Native)
			m.RunNative = run
			c.putMessage(m, max, logf)
		case it.Kind == harness.KindQuestion:
			r, ok := questionRequest(it, c.cwd)
			if !ok {
				c.putMessage(messageOf(it, key, ""), max, logf)
				continue
			}
			run := c.setRequest(r, it, logf)
			m := messageOf(it, key, r.updates[0].Native)
			m.RunNative = run
			c.putMessage(m, max, logf)
		default:
			c.putMessage(messageOf(it, key, ""), max, logf)
		}
	}
}

func (c *conv) setRun(u store.RunUpdate) {
	e := c.runs[u.Native]
	if e == nil {
		e = &runEntry{}
		c.runs[u.Native] = e
	}
	e.u, e.dirty, e.forRequest = u, true, ""
}

// setRequest records a request and makes sure the run it belongs to goes
// to the store with it: the store skips a request whose run it does not
// know, and a request nobody sees is the worst thing that can happen
// here. It returns the run's native id.
func (c *conv) setRequest(r request, it harness.Item, logf func(string, ...any)) string {
	native := r.updates[0].Native
	run := r.updates[0].RunNative
	closed := len(r.updates) > 1
	if run == "" {
		run = "request:" + native
		logf("terminal: %s: the %s's %s came without its turn; it is kept on a run of its own", c.session, c.agent, it.Kind)
	}
	if e := c.runs[run]; e == nil {
		u := store.RunUpdate{Native: run, Phase: "waiting", StartedAt: it.At}
		if u.StartedAt.IsZero() {
			u.StartedAt = time.Now()
		}
		if closed {
			u.Phase, u.EndedAt = "unknown", u.StartedAt
		}
		c.runs[run] = &runEntry{u: u, dirty: true, forRequest: native}
	} else if closed && e.forRequest == native && e.u.EndedAt.IsZero() {
		e.u.Phase, e.u.EndedAt, e.dirty = "completed", it.At, true
		if e.u.EndedAt.IsZero() {
			e.u.EndedAt = e.u.StartedAt
		}
	}
	for i := range r.updates {
		r.updates[i].RunNative = run
	}
	e := c.reqs[native]
	if e == nil {
		e = &reqEntry{}
		c.reqs[native] = e
	}
	e.open, e.updates, e.closed, e.dirty = r.updates[0], r.updates, closed, true
	if r.unanswerable != "" {
		c.unanswerable[native] = r.unanswerable
	} else {
		delete(c.unanswerable, native)
	}
	return run
}

// putMessage keeps the newest copy of an entry in the place it was first
// seen. Past the bound, the oldest entry that is not a request goes, and
// the loss is logged once.
func (c *conv) putMessage(m store.SourceMessage, max int, logf func(string, ...any)) {
	if _, ok := c.pending[m.Key]; !ok {
		if max > 0 && len(c.pending) >= max {
			c.dropOldest(logf)
		}
		c.order = append(c.order, m.Key)
	}
	c.pending[m.Key] = m
}

func (c *conv) dropOldest(logf func(string, ...any)) {
	for _, k := range c.order {
		if m, ok := c.pending[k]; ok && m.RequestNative == "" {
			delete(c.pending, k)
			if c.dropped == 0 {
				logf("terminal: %s: the store is behind; older entries of this conversation are not written", c.session)
			}
			c.dropped++
			return
		}
	}
}

// closeOpen cancels the requests still open, for a conversation the
// terminal no longer shows: nothing typed now could answer them.
func (c *conv) closeOpen() {
	for _, e := range c.reqs {
		if e.closed {
			continue
		}
		closed := e.open
		closed.State = "cancelled"
		e.updates, e.closed, e.dirty = []store.RequestUpdate{e.open, closed}, true, true
		if r := c.runs[e.open.RunNative]; r != nil && r.forRequest != "" && r.u.EndedAt.IsZero() {
			r.u.Phase, r.u.EndedAt, r.dirty = "stopped", r.u.StartedAt, true
		}
	}
}

func (c *conv) idle() bool {
	if c.dirty || !c.created || len(c.pending) > 0 {
		return false
	}
	for _, e := range c.reqs {
		if e.dirty {
			return false
		}
	}
	for _, e := range c.runs {
		if e.dirty {
			return false
		}
	}
	return true
}

func (c *conv) hasRequests() bool {
	for _, e := range c.reqs {
		if e.dirty {
			return true
		}
	}
	return false
}
