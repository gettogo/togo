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
	s, err = e.built(ctx, s, b)
	if err != nil || s.ad == nil {
		return
	}
	s, ok := e.reached(ctx, s)
	if !ok || s.ad == nil || !s.ad.ownStream() {
		return
	}
	s.background.Store(true)
	s.begin()
	s.waitReady(ctx)
}

// reached reports whether the session's agent has an address, and gives the
// session to serve. An address that could not be restored while the session
// was built (a list that failed, a server slow to answer) is looked for again
// on each call; the version check at the session's start then puts it into
// the environment (checkGate). Built without it, the session took its adapter
// from the program installed now, which can be of another major version than
// the agent that runs: the address names the right one, and a session not
// served yet is then built again.
func (e *Engine) reached(ctx context.Context, s *sess) (*sess, bool) {
	hasAddress := func(s *sess) bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.env.Endpoint != ""
	}
	if hasAddress(s) {
		return s, true
	}
	ep, ok := e.endpointFor(ctx, s.id)
	if !ok || !ep.recovered {
		return s, false
	}
	if ep.adapter == s.ad.Adapter.Adapter {
		return s, true
	}
	if a := e.adapters[ep.adapter]; a == nil || !a.matches(s.info.Agent, s.info.Command) {
		return s, false
	}
	e.mu.Lock()
	if e.sessions[s.id] != s || s.begun.Load() {
		e.mu.Unlock()
		return s, false // another call was first, or a client is served by it
	}
	delete(e.sessions, s.id)
	e.mu.Unlock()
	s.cancel()
	next, b := e.tracked(s.info)
	next, err := e.built(ctx, next, b)
	if err != nil {
		return s, false
	}
	return next, next.ad != nil && hasAddress(next)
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
