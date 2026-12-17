package terminal

import (
	"context"

	"github.com/gettogo/togo/helper/internal/harness/engine"
	"github.com/gettogo/togo/helper/internal/session"
	"github.com/gettogo/togo/helper/internal/starts"
)

// A session removed from Togo can come back under its id: its tmux server
// died while the helper went on, and the person restored it, which starts
// a new tmux session with the same id (session.Service.Restore). Which
// start of the id is current, late or ended is the registry's to say
// (starts.Registry); the worker holds one start of each id and is told
// when starts end. A batch the engine published carries no start, so a
// batch alone never revives.

// remove ends the session's conversations for good, unless a later start
// of its id comes back. The registry ends starts up to run, so a start
// held after run stays: it was taken up once run had ended. Worker only.
func (t *Terminal) remove(s *sessionState, run int) {
	if s.run > run {
		return
	}
	s.removed = true
	t.removeConvs(s.id)
}

// taken reports whether info is a start the worker should take: the
// current one, as the registry says, never a late or ended one. It reads
// the registry and never waits for the id: whoever holds it may be ending
// a start and wait, through the pane, on this worker. A session reaches
// the worker only in the hub's events, each sent after the registry
// observed its start, so the start is known by then.
func (t *Terminal) taken(info session.Session) bool {
	return t.opt.Starts.Is(info.ID, info.Run) == starts.Current
}

// revive takes up a restored session in place of the removed one. Nothing
// of the old process carries over: a look for the new one starts afresh,
// and a look still running for the old one answers for nothing (its state
// stays removed). The session's conversations stay ended until its new
// chat shows one. Resumed, the same one goes on under a new generation
// once a look names the new process, so the store ends the old one's turn
// and requests and withdraws what was queued for it. Every run and
// request it had before, here or in the store, is fenced for good (fence.go):
// the new process's feed reads them again as it reads its past, at any
// time, and they are never taken for its own. A fresh chat is a conversation of
// its own, also one the agent has not named yet. run is the start taken
// up. Worker only.
func (t *Terminal) revive(ctx context.Context, old *sessionState, run int) *sessionState {
	// What the record had online was taken in when it was first seen; the
	// removal settled it.
	s := &sessionState{id: old.id, run: run, names: map[string]string{}, listed: true, recordKnown: true, left: true}
	t.sessions[s.id] = s
	for _, c := range t.convs {
		if c.session != s.id {
			continue
		}
		s.namedFirst = true
		t.fenceConv(ctx, c, owner{old.id, old.run})
		c.taken = owner{s.id, run} // what the store holds of before is read with the fence
	}
	return s
}

// settleRevived names the process of a restored session's conversation
// once its fence is read. Worker only.
func (t *Terminal) settleRevived(ctx context.Context, s *sessionState) {
	c := t.convs[s.current]
	if c == nil || !c.revived || s.removed {
		return
	}
	t.readFence(ctx, c)
	t.settle(s)
}

// batchStart is the session a batch of the engine is about. A batch that
// names its start (engine.Published.Run) is judged by it, before the hub's
// first event of the start too: one of an earlier or ended start is
// dropped (nil), the current one is taken up. Worker only.
func (t *Terminal) batchStart(ctx context.Context, p engine.Published) *sessionState {
	s := t.sessionFor(p.Session)
	if p.Run <= 0 {
		return s
	}
	if p.Run < s.run || t.opt.Starts.Is(p.Session, p.Run) != starts.Current {
		return nil
	}
	return t.takeStart(ctx, s, p.Run)
}

// takeStart is s for start run, the current one: when s held another, or
// was removed, that one ended before run, whether word of that came yet
// or not, and run is taken up afresh. Worker only.
func (t *Terminal) takeStart(ctx context.Context, s *sessionState, run int) *sessionState {
	if s.removed || s.known && run != s.run {
		if !s.removed {
			t.remove(s, s.run)
		}
		s = t.revive(ctx, s, run)
	}
	s.run = run
	return s
}
