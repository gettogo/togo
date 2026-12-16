package terminal

import (
	"slices"
	"sync/atomic"
)

// Ready is a conversation a live agent serves now.
type Ready struct {
	ConversationID, SessionID, Agent, Generation string
}

// Online lists live conversations eligible for a writer, as the worker
// last wrote them. It takes only this package's own lock.
func (t *Terminal) Online() []Ready {
	t.mu.Lock()
	defer t.mu.Unlock()
	return slices.Clone(t.online)
}

// Changed signals a roster change. Transcript traffic in an unrelated
// chat must not restart every waiting writer's attachment probes.
func (t *Terminal) Changed() <-chan struct{} {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.changed
}

// announce publishes the current writer roster. Worker only.
func (t *Terminal) announce() {
	var list []Ready
	for _, c := range t.convs {
		if c.availability == "online" && t.serves(c, "send") {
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
	if slices.Equal(t.online, list) {
		t.mu.Unlock()
		return
	}
	t.online = list
	close(t.changed)
	t.changed = make(chan struct{})
	t.mu.Unlock()
}

// Writer carries a fixed reason for withholding Send. The terminal tells
// the writer when a turn or request already keeps the input busy.
type Writer struct {
	SendBlock        string
	WaitingForEditor bool
	busy             atomic.Bool
	OnBusyChange     func()
}

// SetBusy wakes only this writer, and only when its idle state changes.
// The callback runs on the terminal worker and must not block.
func (w *Writer) SetBusy(busy bool) {
	if w.busy.Swap(busy) != busy && w.OnBusyChange != nil {
		w.OnBusyChange()
	}
}

func (w *Writer) Busy() bool { return w.busy.Load() }

// Writer declares an attached writer. A reason disables immediate Send
// while leaving Queue available. A replacement supersedes the old release.
func (t *Terminal) Writer(r Ready, w *Writer) func() {
	t.mu.Lock()
	if t.writers == nil {
		t.writers = make(map[Ready]*Writer)
	}
	t.writers[r] = w
	t.mu.Unlock()
	t.poke()
	return func() {
		t.mu.Lock()
		if t.writers[r] != w {
			t.mu.Unlock()
			return
		}
		delete(t.writers, r)
		t.mu.Unlock()
		t.poke()
	}
}

func (t *Terminal) writer(c *conv) *Writer {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.writers[Ready{ConversationID: c.id, SessionID: c.session, Agent: c.agent, Generation: c.gen}]
}
