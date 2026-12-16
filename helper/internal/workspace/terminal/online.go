package terminal

import "slices"

// Ready is a conversation a live agent serves now.
type Ready struct {
	ConversationID, SessionID, Agent, Generation string
}

// Online lists the conversations live agents serve now, as the worker
// last wrote them. It takes only this package's own lock.
func (t *Terminal) Online() []Ready {
	t.mu.Lock()
	defer t.mu.Unlock()
	return slices.Clone(t.online)
}

// Changed returns a channel that is closed when the list Online gives, or
// the readiness of a binding, may have changed. It is a hint: a caller
// asks again for a new channel and keeps a slow tick of its own.
func (t *Terminal) Changed() <-chan struct{} {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.changed
}

// announce publishes what the worker now knows: the list of conversations
// served, and that bindings may read differently. Worker only.
func (t *Terminal) announce() {
	var list []Ready
	for _, c := range t.convs {
		if c.availability == "online" {
			list = append(list, Ready{ConversationID: c.id, SessionID: c.session, Agent: c.agent, Generation: c.gen})
		}
	}
	slices.SortFunc(list, func(a, b Ready) int {
		if a.ConversationID < b.ConversationID {
			return -1
		}
		if a.ConversationID > b.ConversationID {
			return 1
		}
		return 0
	})
	t.mu.Lock()
	t.online = list
	close(t.changed)
	t.changed = make(chan struct{})
	t.mu.Unlock()
}

// PiWriter publishes readiness only after the lane can accept a command.
// The release removes this writer, never a later one for the same chat.
func (t *Terminal) PiWriter(r Ready) func() {
	t.mu.Lock()
	if t.writers == nil {
		t.writers = make(map[Ready]int)
	}
	t.writers[r]++
	t.mu.Unlock()
	t.poke()
	return func() {
		t.mu.Lock()
		t.writers[r]--
		if t.writers[r] == 0 {
			delete(t.writers, r)
		}
		t.mu.Unlock()
		t.poke()
	}
}

func (t *Terminal) hasWriter(c *conv) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.writers[Ready{ConversationID: c.id, SessionID: c.session, Agent: c.agent, Generation: c.gen}] > 0
}
