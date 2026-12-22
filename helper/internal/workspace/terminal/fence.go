package terminal

import (
	"context"
	"maps"
	"time"

	"github.com/gettogo/togo/helper/internal/workspace/store"
)

// fence is what a conversation ran and asked under earlier starts of its
// session (revive.go), each with the start it belongs to. The agents' run
// ids do not come again from another process: Claude Code's and Pi's are
// record ids, Codex's turn ids are UUIDs. A request id may: Codex numbers
// its server requests afresh in each process. So a request is fenced by
// its id together with the occurrence it was asked under, or, when its
// transport gives none, by the run it was asked on.
//
// The store records on each run and request the session and start it
// belongs to, so what a fence holds is found again after any number of
// helper restarts (store.FenceOf); what a replay brings is written with
// the start it is fenced for, not the one that reads it again.
type fence struct {
	runs map[string]owner
	reqs map[string]owner // native + "\x00" + occurrence
}

// owner is the session and start a run or request belongs to.
type owner struct {
	session string
	start   int
}

func newFence() *fence { return &fence{runs: map[string]owner{}, reqs: map[string]owner{}} }

// with is f, made when nil, with what c holds now, as of start o.
func (f *fence) with(c *conv, o owner) *fence {
	if f == nil {
		f = newFence()
	}
	for n := range c.runs {
		if _, ok := f.runs[n]; !ok {
			f.runs[n] = o
		}
	}
	for _, e := range c.reqs {
		f.addRequest(e.open.Native, e.open.Occurrence, e.open.RunNative, o)
	}
	return f
}

func (f *fence) addRequest(native, occurrence, run string, o owner) {
	key, m := native+"\x00"+occurrence, f.reqs
	if occurrence == "" {
		if run == "" {
			return
		}
		key, m = run, f.runs
	}
	if _, ok := m[key]; !ok {
		m[key] = o
	}
}

func (f *fence) hasRun(run string) bool {
	if f == nil || run == "" {
		return false
	}
	_, ok := f.runs[run]
	return ok
}

// has reports a request asked before the restore, or on a run of then.
func (f *fence) has(u store.RequestUpdate) bool {
	_, ok := f.ownerOf(u)
	return ok
}

func (f *fence) ownerOf(u store.RequestUpdate) (owner, bool) {
	if f == nil {
		return owner{}, false
	}
	if u.Occurrence != "" {
		if o, ok := f.reqs[u.Native+"\x00"+u.Occurrence]; ok {
			return o, true
		}
	}
	if u.RunNative == "" {
		return owner{}, false
	}
	o, ok := f.runs[u.RunNative]
	return o, ok
}

// join is f, made when nil, with what g fences too.
func (f *fence) join(g *fence) *fence {
	if g == nil {
		return f
	}
	if f == nil {
		f = newFence()
	}
	maps.Copy(f.runs, g.runs)
	maps.Copy(f.reqs, g.reqs)
	return f
}

// stamp names in r the session and start each run and request belongs
// to: a fenced one keeps its earlier start, anything else is of the start
// its session runs now. The store keeps what it first recorded.
func (c *conv) stamp(r *store.Reading, run int) {
	now := owner{c.session, run}
	for i := range r.Runs {
		o := now
		if c.fence != nil {
			if was, ok := c.fence.runs[r.Runs[i].Native]; ok {
				o = was
			}
		}
		r.Runs[i].Session, r.Runs[i].Start = o.session, o.start
	}
	for i := range r.Requests {
		o, ok := c.fence.ownerOf(r.Requests[i])
		if !ok {
			o = now
		}
		r.Requests[i].Session, r.Requests[i].Start = o.session, o.start
	}
}

// fencedNative reports a run of c, or a request c holds, from before.
func (c *conv) fencedNative(native string) bool {
	if c.fence.hasRun(native) {
		return true
	}
	e := c.reqs[native]
	return e != nil && c.fence.has(e.open)
}

// fenceStore is a store that says what a conversation holds of earlier
// starts of a session.
type fenceStore interface {
	FenceOf(ctx context.Context, conversation, session string, start int) (runs, requests []store.Fenced, err error)
}

// readStored adds to f what the store holds of conversation from starts
// of session before start. It reports how much that was.
func (f *fence) readStored(ctx context.Context, st fenceStore, conversation, session string, start int) (int, error) {
	runs, reqs, err := st.FenceOf(ctx, conversation, session, start)
	if err != nil {
		return 0, err
	}
	for _, r := range runs {
		if _, ok := f.runs[r.Native]; !ok {
			f.runs[r.Native] = owner{session, r.Start}
		}
	}
	for _, q := range reqs {
		f.addRequest(q.Native, q.Occurrence, q.Run, owner{session, q.Start})
	}
	return len(runs) + len(reqs), nil
}

// readFence adds what the store holds of the conversation from earlier
// starts of its session to its fence. One that cannot be read is read
// again at the next step; meanwhile the conversation stays held. Worker
// only.
func (t *Terminal) readFence(ctx context.Context, c *conv) {
	if c.fenceRead || c.fence == nil {
		return
	}
	rd, ok := t.store().(fenceStore)
	s := t.sessions[c.session]
	if !ok || s == nil {
		c.fenceRead = true
		return
	}
	if _, err := c.fence.readStored(ctx, rd, c.id, s.id, s.run); err != nil {
		t.soon(t.opt.Retry)
		return
	}
	c.fenceRead = true
}

// fenceRun is a run as the conversation records it: one it had before
// its session was restored is over, whatever a reread of the past says.
// It is written ended, as newGeneration writes the old process's, so the
// entries that point at it find it.
func (c *conv) fenceRun(u store.RunUpdate, at time.Time) store.RunUpdate {
	if !c.fence.hasRun(u.Native) || !u.EndedAt.IsZero() {
		return u
	}
	u.Phase, u.Reason, u.EndedAt = "stopped", "exited", at
	if u.EndedAt.IsZero() {
		u.EndedAt = u.StartedAt
	}
	if u.EndedAt.IsZero() {
		u.EndedAt = time.Now()
	}
	return u
}

// fenceRequest is a request as the conversation records it: one asked
// before its session was restored is closed; the new process cannot
// answer it.
func (c *conv) fenceRequest(r request) request {
	if len(r.updates) > 1 || !c.fence.has(r.updates[0]) {
		return r
	}
	closed := r.updates[0]
	closed.State = "cancelled"
	r.updates = []store.RequestUpdate{r.updates[0], closed}
	r.route, r.unanswerable = nil, ""
	return r
}

// fenceConv fences what c ran and asked so far, as of start was, here and
// in the store: its session was started again, and what comes of before
// is the earlier process's. Worker only.
func (t *Terminal) fenceConv(ctx context.Context, c *conv, was owner) {
	c.fence = c.fence.with(c, was)
	c.fenceRead = false
	t.readFence(ctx, c)
	hold(c)
}

// hold keeps c as a restored chat: nothing of its runs, requests and
// entries is written until a look names the new process and its fence is
// read whole (settleRevived).
func hold(c *conv) {
	c.inc, c.revived, c.readBack, c.historyOnly = Incarnation{}, true, false, false
	c.pid, c.pidMoved, c.shownAt = 0, false, time.Time{}
}

// takeUp is c shown for session s: what the store holds of it from lower
// starts of s, after a helper restart or under another name, is fenced as
// a restore seen here fences it; what it holds of s's own start stays its
// own. It is asked once for each start. When the store cannot say, c is
// held until the read is made again (readFence) and succeeds. Worker only.
func (t *Terminal) takeUp(ctx context.Context, s *sessionState, c *conv) {
	if c.taken == (owner{s.id, s.run}) {
		return
	}
	rd, ok := t.store().(fenceStore)
	if !ok {
		return
	}
	c.taken = owner{s.id, s.run}
	f := newFence()
	n, err := f.readStored(ctx, rd, c.id, s.id, s.run)
	if err != nil {
		c.fence, c.fenceRead = c.fence.join(newFence()), false
		hold(c)
		t.soon(t.opt.Retry)
		return
	}
	if n == 0 {
		return
	}
	c.fence = c.fence.join(f)
	if !c.revived {
		hold(c)
		c.fenceRead = true
	}
}

// fenceMerged follows the store's merge of c into the conversation into.
// What either fenced stays fenced: the older one's past is not the new
// process's for being merged into the chat it names. One the worker does
// not hold (after a helper restart) has what it holds of earlier starts
// of c's session fenced; a store that cannot say leaves it unfenced and
// says so in the log. Call it before c takes into's id. Worker only.
func (t *Terminal) fenceMerged(ctx context.Context, c *conv, into string) {
	if held := t.convs[into]; held != nil {
		c.fence = c.fence.join(held.fence)
		return
	}
	rd, ok := t.store().(fenceStore)
	s := t.sessions[c.session]
	if !ok || s == nil {
		return
	}
	f := newFence()
	if _, err := f.readStored(ctx, rd, into, s.id, s.run); err != nil {
		t.opt.Logf("workspace: %s merged into %s; its earlier start could not be fenced: %v", c.id, into, err)
		return
	}
	c.fence = c.fence.join(f)
}

// reading is c's next reading (conv.reading), each run and request in it
// named with the session and start it belongs to.
func (t *Terminal) reading(c *conv, u store.ConversationUpdate) (store.Reading, func()) {
	r, commit := c.reading(t.opt.Page, u, t.held(c))
	// What was taken in before the fence could be read is fenced as it is
	// written: an earlier start's run is written ended, and the store
	// cancels what was asked on it.
	for i := range r.Runs {
		r.Runs[i] = c.fenceRun(r.Runs[i], time.Time{})
	}
	run := 0
	if s := t.sessions[c.session]; s != nil {
		run = s.run
	}
	c.stamp(&r, run)
	said := t.sayWaiting(c, r.Conversation)
	return r, func() { commit(); said() }
}
