package terminal

import (
	"context"
	"time"

	"github.com/gettogo/togo/helper/internal/workspace/store"
)

// fence is what a conversation ran and asked before its session was
// restored (revive.go). The agents' run ids do not come again from
// another process: Claude Code's and Pi's are record ids, Codex's turn
// ids are UUIDs. A request id may: Codex numbers its server requests
// afresh in each process. So a request is fenced by its id together with
// the occurrence it was asked under, or, when its transport gives none,
// by the run it was asked on.
type fence struct {
	runs map[string]bool
	reqs map[string]bool // native + "\x00" + occurrence
}

// with is f, made when nil, with what c holds now.
func (f *fence) with(c *conv) *fence {
	if f == nil {
		f = &fence{runs: map[string]bool{}, reqs: map[string]bool{}}
	}
	for n := range c.runs {
		f.runs[n] = true
	}
	for _, e := range c.reqs {
		f.addRequest(e.open.Native, e.open.Occurrence, e.open.RunNative)
	}
	return f
}

func (f *fence) addRequest(native, occurrence, run string) {
	if occurrence != "" {
		f.reqs[native+"\x00"+occurrence] = true
	} else if run != "" {
		f.runs[run] = true
	}
}

func (f *fence) hasRun(run string) bool { return f != nil && run != "" && f.runs[run] }

// has reports a request asked before the restore, or on a run of then.
func (f *fence) has(u store.RequestUpdate) bool {
	if f == nil {
		return false
	}
	return f.hasRun(u.RunNative) || u.Occurrence != "" && f.reqs[u.Native+"\x00"+u.Occurrence]
}

// fencedNative reports a run of c, or a request c holds, from before.
func (c *conv) fencedNative(native string) bool {
	if c.fence.hasRun(native) {
		return true
	}
	e := c.reqs[native]
	return e != nil && c.fence.has(e.open)
}

// readFence adds what the store holds of the conversation to its fence.
// One that cannot be read is read again at the next step; meanwhile the
// conversation stays held. Worker only.
func (t *Terminal) readFence(ctx context.Context, c *conv) {
	if c.fenceRead || c.fence == nil {
		return
	}
	rd, ok := t.store().(interface {
		FenceOf(ctx context.Context, conversation string) ([]string, []store.FencedRequest, error)
	})
	if !ok {
		c.fenceRead = true
		return
	}
	runs, reqs, err := rd.FenceOf(ctx, c.id)
	if err != nil {
		t.soon(t.opt.Retry)
		return
	}
	for _, n := range runs {
		c.fence.runs[n] = true
	}
	for _, r := range reqs {
		c.fence.addRequest(r.Native, r.Occurrence, r.Run)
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
