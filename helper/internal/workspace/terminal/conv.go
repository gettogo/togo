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
	// events counts the runs and requests that began or ended here, so a
	// sender can tell whether anything a person would see happened.
	events uint64
	// last is the newest turn begun here: the prompt that began it and
	// the events it alone accounts for.
	last TurnCount
	// prompts holds the first prompt of each recent turn by the turn's
	// native id, for the generation promptsGen: a prompt and its turn can
	// be published apart, in either order.
	prompts     map[string]string
	promptOrder []string
	promptsGen  string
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
	// unidentified: the store did not hold the conversation, so it was
	// created under the generation of a process not identified yet;
	// nameSent: the store was given the agent's name for it.
	unidentified, nameSent bool
	// adopts is that unidentified generation once the process was found:
	// the store moves what it holds under it to gen (store.Adopts).
	adopts string
	// stored is the generation the store holds the conversation under, as
	// far as this process knows. shownAt is when this process first
	// showed it without a known process, pid the pane's pid a failed look
	// saw then, and pidMoved that a later failed look saw another one.
	stored   string
	shownAt  time.Time
	pid      int
	pidMoved bool
	// ahead: placed from what the session waits on before any batch named
	// it; a batch naming no chat in the same generation is this one.
	ahead bool
	// fromRecord: shown after a restart as the one the store had online,
	// before any batch named the chat; a read naming none is of it.
	fromRecord bool
	// retryAt: its last write failed; it is not tried again before.
	retryAt time.Time
	// before holds the runs and requests the conversation had when its
	// agent was started again: the old process's, which end with it.
	before map[string]bool
	// beforeAll: the store could not say what it held; all is the old one's.
	beforeAll bool
	// revived: its session was removed and came back (revive.go): it is
	// held until a look names the new process and its fence is read whole
	// (fenceRead). fence holds the runs and requests it had before: never
	// the new process's, whenever they come again.
	revived, fenceRead bool
	fence              *fence
	// taken is the session and start it was last taken up under, once
	// what the store holds of earlier starts was read (takeUp).
	taken owner
	// offered is what the store was last told the conversation offers.
	offered map[string]store.Offer
	waiting waitingNote

	order   []string
	pending map[string]store.SourceMessage
	runs    map[string]*runEntry
	reqs    map[string]*reqEntry
	// unanswerable says, by request, why a person cannot answer it here;
	// missing when an open request was first found no longer waited on.
	unanswerable map[string]string
	// calls are the commands the agent asked to run and has not finished.
	calls   openCalls
	missing map[string]time.Time
	dropped int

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
	// readBack: only its open requests are known, read back from the
	// store (recover.go); what the store holds of it otherwise stands
	// until a session shows it or leaves it.
	readBack bool
	// historyOnly: of a conversation not placed yet, only its history is
	// written (knowRecorded); recorded is the history the record held
	// before, which stands again if nothing of it is read.
	historyOnly              bool
	recorded, recordedReason string
	// history is how far the engine has read the conversation's history,
	// with why it cannot be (engine.HistoryLoading and the rest); empty
	// for one no session shows in this process.
	history, historyReason string

	// given: a person gave the session its name (session.Session.Named).
	// agentTitle is the agent's own title for the conversation and
	// subject what its first prompt is about, as this process read them:
	// a new conversation is a new conv, and the store keeps what a
	// restart forgets (store.TitleGiven and the rest).
	// titleGone: the agent took its title back, and the store gives the
	// next kind its place.
	// tail: this process read the history from its end only, so subject
	// is not the first prompt's and the store is not told it is.
	given, titleGone, tail bool
	agentTitle, subject    string
}

type runEntry struct {
	u     store.RunUpdate
	dirty bool
	// madeUp: made up to carry requests whose run the store would not
	// know otherwise. Several may share it, as approvals asked in a turn
	// this process never saw do: it ends when the last of them closes, as
	// the store cancels whatever is still open on a run that ended.
	madeUp bool
	// held is an end reported while a request open on the run was still
	// waited on; it is written once no request is open on it.
	held *store.RunUpdate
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
		unanswerable: map[string]string{}, missing: map[string]time.Time{}, availability: "online"}
}

// approvals is what the approval store says of a request: what it holds
// open, and how one ended that Togo answered.
type approvals interface {
	lookup(session, requestID string) (wire.Approval, bool)
	ended(requestID string) (decision, choice string)
}

// apply takes in one published batch. logf reports a request that came
// without the run it belongs to.
func (c *conv) apply(p engine.Published, src approvals, max int, logf func(string, ...any)) {
	if p.Restoring && !c.restoring && c.pos > 0 {
		// The agent's records are read again from their start: a new
		// identity, so nothing written under the old one is credited to it.
		c.replays++
		c.replaces, c.identity, c.pos = c.identity, c.native+"#"+strconv.Itoa(c.replays), 0
	}
	if p.Restoring && !c.restoring && c.tail {
		// The history is read again from its start: what a tail gave up
		// to is given up, so the first prompt is found.
		c.tail, c.subject = false, ""
	}
	c.restoring = p.Restoring
	c.reread = c.reread || p.Restoring
	if p.History != "" && (p.History != c.history || p.HistoryReason != c.historyReason) {
		c.history, c.historyReason, c.dirty = p.History, p.HistoryReason, true
	}
	// A history read from its end only: the first prompt seen is not the
	// first, here or after more is read, until it is read from its start.
	c.tail = c.tail || c.history == engine.HistoryPartial
	if p.Status != nil {
		st := *p.Status
		c.status, c.dirty = &st, true
	}
	if p.Version != "" && p.Version != c.version {
		c.version = p.Version
	}
	// A title that may hold a secret counts as none: as if taken back.
	if t := cleanTitle(p.Title); t != "" && t != c.agentTitle {
		c.agentTitle, c.titleGone, c.dirty = t, false, true
	} else if (p.TitleGone || (p.Title != "" && t == "")) && !c.titleGone {
		c.agentTitle, c.titleGone, c.dirty = "", true, true
	}
	if c.promptsGen != c.gen {
		c.prompts, c.promptOrder, c.promptsGen, c.last = nil, nil, c.gen, TurnCount{}
	}
	for _, it := range p.Items {
		c.takeSubject(it)
		c.calls.take(it)
		if it.Kind == harness.KindUser && it.Parent == "" && it.TurnID != "" {
			c.notePrompt(it.TurnID, it.ID)
		}
		if u, ok := runOf(it); ok {
			c.setRun(c.fenceRun(u, it.At))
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
			a, known := src.lookup(c.session, it.Approval.RequestID)
			var prior *store.RequestUpdate
			if e := c.reqs[it.Approval.RequestID]; e != nil {
				prior = &e.open
			} else if it.Approval.Resolved == "" {
				// An approval opens in the record from what the session
				// waits on, which knows whether a question item stands for
				// it: an item alone could record one prompt twice.
				continue
			}
			r, ok := c.approvalRequest(it, a, known, prior)
			if ok {
				r = c.fenceRequest(r)
			}
			if !ok {
				// A closed approval nothing is known of any more is left as
				// the store has it.
				continue
			}
			if last := &r.updates[len(r.updates)-1]; last.State == "answered" && it.Approval.Resolved == wire.ResolutionPhone {
				// Answered from here: the approval store kept what was chosen.
				last.Decision, last.ChoiceID = src.ended(it.Approval.RequestID)
			}
			run := c.setRequest(r, it, logf)
			m := messageOf(it, key, r.updates[0].Native)
			m.RunNative = run
			c.putMessage(m, max, logf)
		case it.Kind == harness.KindQuestion:
			r, ok := keysRequest(c.agent, it, c.cwd)
			if ok {
				r = c.fenceRequest(r)
			}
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
	if e.u.Native == "" || e.u.EndedAt.IsZero() != u.EndedAt.IsZero() {
		c.events++
		switch {
		case e.u.Native == "":
			c.last = TurnCount{Native: u.Native, Prompt: c.prompts[u.Native], First: c.events, Count: 1}
		case c.last.Native == u.Native:
			c.last.Count++
		}
	}
	if !u.EndedAt.IsZero() && c.openOn(u.Native, "") {
		// A request open on the run is still waited on: the run is not
		// over for the person, whatever a reread of the agent's past says
		// for a moment. Its end waits until no request is open on it.
		end := u
		e.held = &end
		if e.u.Native == "" {
			e.u, e.dirty = u, true
			e.u.Phase, e.u.EndedAt = "waiting", time.Time{}
		}
		return
	}
	e.u, e.dirty, e.madeUp, e.held = u, true, false, nil
	if !u.EndedAt.IsZero() {
		c.runEnded(u.Native)
		c.calls.turnEnded(u.Native)
	}
}

// openOn reports whether a request other than except is open on the run.
func (c *conv) openOn(run, except string) bool {
	for native, e := range c.reqs {
		if native != except && !e.closed && e.open.RunNative == run {
			return true
		}
	}
	return false
}

// setRequest records a request and makes sure the run it belongs to goes
// to the store with it: the store skips a request whose run it does not
// know, and a request nobody sees is the worst thing that can happen
// here. It returns the run's native id.
func (c *conv) setRequest(r request, it harness.Item, logf func(string, ...any)) string {
	native := r.updates[0].Native
	run := r.updates[0].RunNative
	closed := len(r.updates) > 1
	if e := c.reqs[native]; e != nil && !e.closed && e.open.RunNative != "" && !r.move {
		// An open request keeps its run: the store holds a request per
		// run, and moving it would leave a row behind. Only its run
		// ending moves it (keepOpen).
		run = e.open.RunNative
	}
	if run == "" {
		run = store.MadeUpRun(native)
		logf("terminal: %s: the %s's %s came without its turn; it is kept on a run of its own", c.session, c.agent, it.Kind)
	} else if c.runs[run] == nil && !closed && (c.reqs[native] == nil || c.reqs[native].closed) {
		// A turn this process never saw may have ended before it started,
		// and the store opens nothing on a run that ended: a request that
		// is still waited on goes on a run of its own.
		run = store.MadeUpRun(native)
	}
	if e := c.runs[run]; e == nil {
		u := store.RunUpdate{Native: run, Phase: "waiting", StartedAt: it.At}
		if u.StartedAt.IsZero() {
			u.StartedAt = time.Now()
		}
		if closed {
			u.Phase, u.EndedAt = "unknown", u.StartedAt
		}
		c.runs[run] = &runEntry{u: u, dirty: true, madeUp: true}
	} else if closed && e.madeUp && e.u.EndedAt.IsZero() && !c.openOn(run, native) {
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
	if e.updates == nil || e.closed != closed {
		c.events++
	}
	open := r.updates[0]
	// A transcript can close a live form. Losing its hook on closure
	// is not a new ask and must not invalidate the answer in flight.
	if closed && !e.closed && r.route != nil && e.open.ResponseMode == "live" {
		live := open
		live.ResponseMode = "live"
		if sameRequest(e.open, live, run) {
			open, r.updates[0], r.updates[1].ResponseMode = live, live, "live"
		}
	}
	if !e.closed && e.open.RunNative != "" && e.open.RunNative != run && !closed {
		// It moves to another run and stays the same question to the
		// person: the store keeps its id.
		r.updates[0].MovedFrom = e.open.RunNative
	}
	if !closed {
		open.Unanswerable, r.updates[0].Unanswerable = r.unanswerable, r.unanswerable
	}
	e.open, e.updates, e.closed, e.dirty = open, r.updates, closed, true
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

// closeOpen closes the requests still open, for a conversation the
// terminal no longer shows: nothing typed now could answer them. They are
// closed where a person sees it, never dropped.
func (c *conv) closeOpen() {
	for id := range c.reqs {
		c.closeRequest(id, "cancelled")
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

// newGeneration follows the store when another process serves the
// conversation: it ends the old one's runs and cancels its requests. What
// this process knows of them is forgotten, except what entries still to
// be written point at: those are written again, ended, under the new
// generation, so each entry still finds its run and request. Runs and
// requests ours says are the new process's own (begun after a relaunch,
// held while it was not known) go on as they are.
func (c *conv) newGeneration(at time.Time, ours func(native string) bool) {
	if ours == nil {
		ours = func(string) bool { return false }
	}
	runs, reqs := map[string]*runEntry{}, map[string]*reqEntry{}
	for n, e := range c.reqs {
		if ours(n) {
			reqs[n] = e
		}
	}
	for n, r := range c.runs {
		if ours(n) {
			runs[n] = r
		}
	}
	for _, m := range c.pending {
		if e := c.reqs[m.RequestNative]; m.RequestNative != "" && e != nil && !ours(m.RequestNative) {
			closed := e.open
			closed.State = "cancelled"
			reqs[m.RequestNative] = &reqEntry{open: e.open, updates: []store.RequestUpdate{e.open, closed}, closed: true, dirty: true}
		}
	}
	for _, e := range reqs {
		if r := c.runs[e.open.RunNative]; r != nil {
			runs[e.open.RunNative] = r
		}
	}
	for _, m := range c.pending {
		if r := c.runs[m.RunNative]; m.RunNative != "" && r != nil {
			runs[m.RunNative] = r
		}
	}
	for n, r := range runs {
		if r.u.EndedAt.IsZero() && !ours(n) {
			r.u.Phase, r.u.Reason, r.u.EndedAt = "stopped", "exited", at
		}
		r.dirty = true
	}
	c.runs, c.reqs = runs, reqs
}
