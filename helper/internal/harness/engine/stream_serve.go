package engine

import (
	"context"

	"github.com/gettogo/togo/helper/internal/harness/spec"
	"github.com/gettogo/togo/helper/internal/session"
)

// A session is served from the first time an app asks for it or its agent's
// first hook arrives. An agent that is only followed on the event stream of
// its own server (OpenCode, Kilo) runs no hook, and its stream does not
// repeat what it told before it was opened: neither that the terminal made a
// conversation nor the prompt that did. A turn typed at the desk before the
// first app opened the chat was therefore of no conversation the helper knew,
// and the past is read by the conversation's id. The server cannot be asked
// for the id later: its session list is the one every OpenCode of the machine
// shares, so the folder or the time of a session there says nothing about
// which terminal shows it. The stream of the session's own server is the only
// exact word, so it is followed from the agent's launch and again from the
// helper's start. The conversation is then kept under run/harness
// (saveConversation), as for a chat an app has open.

// OwnStream reports a session whose agent is told of only by the event
// stream of its own server, and which is not served yet.
func (e *Engine) OwnStream(info session.Session) bool {
	if !info.Managed || e.Serving(info.ID) {
		return false
	}
	for _, a := range e.adapters {
		if a.matches(info.Agent, info.Command) && a.ownStream() {
			return true
		}
	}
	return false
}

// ServeStream serves a session OwnStream reports, when the helper launched
// its agent with an address of its own. It does not wait for the history, so
// a slow one holds up no session that was just created.
func (e *Engine) ServeStream(ctx context.Context, id string) {
	s, b, err := e.find(ctx, id)
	if err != nil {
		return
	}
	s, first, err := e.claimed(ctx, s, b, func(s *sess, reached bool) bool {
		return reached && s.ad != nil && s.ad.ownStream()
	})
	if err != nil || !first {
		return
	}
	s.background.Store(true)
	s.begin()
	s.waitReady(ctx)
}

// claimTries bounds how often a claim starts over on a session replaced
// meanwhile.
const claimTries = 5

// claimed waits for the session's build and claims it for being served: the
// one way to it, for a client and for ServeStream. Both may come at once, and
// the session may be replaced under them, so what is claimed is checked under
// the engine's lock to be the one the engine has. From the claim on it is
// never built again (readdressed). want, when set, is asked before the claim
// and told whether the agent has an address; when it says no, nothing is
// claimed. first is whether this call claimed it.
func (e *Engine) claimed(ctx context.Context, s *sess, b *building, want func(s *sess, reached bool) bool) (_ *sess, first bool, err error) {
	for range claimTries {
		if s, err = e.built(ctx, s, b); err != nil {
			return nil, false, err
		}
		var reached, replaced bool
		if !s.begun.Load() {
			reached, replaced = e.readdressed(ctx, s)
		}
		take := want == nil || want(s, reached)
		id := s.id
		e.mu.Lock()
		// Waiting for the address may have outlasted the request. A
		// cancellation is no evidence that the installed version fits.
		if err := ctx.Err(); err != nil {
			e.mu.Unlock()
			return nil, false, err
		}
		if e.sessions[id] == s {
			first = take && !s.begun.Swap(true)
			e.mu.Unlock()
			return s, first, nil
		}
		// Removal detaches even a begun session before cancelling it.
		// Follow a replacement, but only an adapter change asks for a
		// new lookup when there is no session left.
		s, b = e.sessions[id], e.builds[id]
		e.mu.Unlock()
		if s == nil && b == nil {
			if !replaced {
				return nil, false, session.ErrNotFound
			}
			if s, b, err = e.find(ctx, id); err != nil {
				return nil, false, err
			}
		}
	}
	return nil, false, session.ErrNotFound
}

// readdressed reports whether the session's agent has an address. One that
// could not be restored while the session was built (a list that failed, a
// server slow to answer) is looked for again; the version check at the
// session's start then puts it into the environment (checkGate). Built
// without it, the session took its adapter from the program installed now,
// which can be of another major version than the agent that runs. The address
// names the right one, and an unclaimed session is then let go of: replaced
// says the caller has to look the session up again, which builds it anew.
func (e *Engine) readdressed(ctx context.Context, s *sess) (reached, replaced bool) {
	if s.ad == nil || s.ad.Adapter == nil || s.ad.Endpoint == nil {
		return false, false
	}
	s.mu.Lock()
	known := s.env.Endpoint != ""
	s.mu.Unlock()
	if known {
		return true, false
	}
	ep, ok := e.endpointFor(ctx, s.id)
	if !ok || !ep.recovered {
		return false, false
	}
	if ep.adapter == s.ad.Adapter.Adapter {
		return true, false
	}
	if a := e.adapters[ep.adapter]; a == nil || !a.matches(s.info.Agent, s.info.Command) {
		return false, false
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if ctx.Err() != nil || s.begun.Load() {
		return false, false
	}
	if e.sessions[s.id] == s {
		delete(e.sessions, s.id)
		s.cancel()
	}
	return false, true
}

// historiesAtOnce bounds the histories read together for sessions no client
// asked for: each can hold historyBytesMax, and a helper that starts finds
// all of them at once. Their streams are followed meanwhile.
const historiesAtOnce = 3

// historySlot waits for the session's turn to read its history and returns
// what ends it. A session a client asks for waits no longer, and one being
// waited for goes on at once.
func (e *Engine) historySlot(s *sess) (release func()) {
	if !s.background.Load() {
		return func() {}
	}
	select {
	case <-s.asked:
		return func() {}
	default:
	}
	select {
	case e.histSlots <- struct{}{}:
		return func() { <-e.histSlots }
	case <-s.asked:
	case <-s.ctx.Done():
	}
	return func() {}
}

// ownStream reports an adapter with a stream feed whose past is read by the
// conversation's id.
func (a *adapter) ownStream() bool {
	for _, f := range a.Feeds {
		if f.History != nil && kindOf(f.Kinds) == spec.KindSSE {
			return true
		}
	}
	return false
}
