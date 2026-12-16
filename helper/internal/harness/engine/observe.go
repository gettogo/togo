package engine

import (
	"github.com/gettogo/togo/helper/internal/harness"
)

// Observer is told what the engine published to a session's chat, after
// redaction and limits, in the order the chat got it. It runs with the
// session's lock held, so it must copy what it keeps, never block and never
// call back into the engine. It only watches: nothing it does reaches the
// agent or the chat.
type Observer interface {
	Published(Published)
}

// Published is one batch the engine published to a session's chat.
type Published struct {
	Session string
	// Adapter and Version name the adapter serving the session and the
	// agent version its gate saw ("" when unknown).
	Adapter, Version string
	// Conversation is the agent's own id for the conversation the chat
	// shows: the one the mappers name (harness.StateConversation), else the
	// agent's session id, else empty. Named tells the two apart: true only
	// when a mapper named the conversation itself.
	Conversation string
	Named        bool
	// Generation counts the times the chat started over in this engine,
	// which it does for a new conversation in the same terminal.
	Generation uint64
	// Mapped is true when the items came from the agent's own records
	// through the adapter's mappers. The engine's own notes (a prompt the
	// phone sent before the agent recorded it, notices about the helper)
	// are not: their ids are the engine's and do not survive a restart.
	Mapped bool
	// Restoring is true while a feed's past is read again: when the
	// session starts, after a helper restart, and when the agent's file was
	// cut or replaced.
	Restoring bool
	Items     []harness.Item
	// Native maps the id the engine gave a prompt from the phone to the
	// agent's own id for it, once the agent recorded it: the item is then
	// published under the phone's id, and only the agent's id is the same
	// after a restart.
	Native map[string]string
	// Status is the status block this batch set, merged as the chat shows
	// it; nil when the batch did not change it.
	Status *harness.StatusBlock
}

type observerBox struct{ o Observer }

// SetObserver makes o see every batch published from now on; nil stops it.
// Sessions already running are not replayed to it, so it is set before
// the engine serves any.
func (e *Engine) SetObserver(o Observer) {
	if o == nil {
		e.observer.Store(nil)
		return
	}
	e.observer.Store(&observerBox{o})
}

// observeLocked hands a published batch to the observer, if there is one.
func (s *sess) observeLocked(items []harness.Item, status *harness.StatusBlock, mapped bool) {
	box := s.e.observer.Load()
	if box == nil || s.ad == nil || (len(items) == 0 && status == nil) {
		return
	}
	st, _ := s.mapperStateLocked()
	conv, named := st[StateConversation], true
	if conv == "" {
		conv, named = st["harness_session"], false
	}
	var native map[string]string
	for agentID, phoneID := range s.phoneAlias {
		if native == nil {
			native = map[string]string{}
		}
		native[phoneID] = agentID
	}
	box.o.Published(Published{Session: s.id, Adapter: s.ad.Adapter.Adapter, Version: s.version,
		Conversation: conv, Named: named, Generation: s.convGen, Mapped: mapped, Restoring: s.restoring,
		Items: items, Native: native, Status: status})
}

// publishMappedLocked publishes what the mappers made of the agent's own
// records, so an observer can tell them from the engine's own notes.
func (s *sess) publishMappedLocked(items []harness.Item, ops []harness.Op) {
	s.fromAgent = true
	s.publishLocked(items, ops)
	s.fromAgent = false
}
