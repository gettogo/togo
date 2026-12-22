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
	if err != nil || s.ad == nil || !s.ad.ownStream() || s.env.Endpoint == "" {
		return
	}
	s.begin()
	s.waitReady(ctx)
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
