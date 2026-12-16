package engine

import (
	"context"
	"sync"
)

// A dispatcher belongs to a physical session across conversations.
// The legacy engine owns it today. Its token changes on retirement,
// even if the session ID is reused.
type targetDispatcher struct {
	writer sync.Mutex
	token  uint64
	users  int // waiting or holding the writer
}

// Hold the registry only to select, retire or pin a target. In particular
// neither waiting for a writer nor any I/O happens under this lock.
var targets = struct {
	sync.Mutex
	next uint64
	byID map[string]*targetDispatcher
}{byID: make(map[string]*targetDispatcher)}

func targetLocked(id string) *targetDispatcher {
	d := targets.byID[id]
	if d == nil {
		d = &targetDispatcher{}
		targets.byID[id] = d
	}
	if d.token == 0 {
		targets.next++
		d.token = targets.next
	}
	return d
}

// retireTarget invalidates selected work immediately. A replacement
// owner must still wait behind the old writer, including a writer that
// has the pane or an API call in progress.
func retireTarget(id string) {
	targets.Lock()
	defer targets.Unlock()
	if d := targets.byID[id]; d != nil {
		d.token = 0
		if d.users == 0 {
			delete(targets.byID, id)
		}
	}
}

// Each call gets its own handle. Pin the shared writer before waiting
// and release the pin after unlocking, including a failed try.
type targetWriter struct {
	id   string
	held *targetDispatcher
}

func typingLock(id string) *targetWriter { return &targetWriter{id: id} }

func (w *targetWriter) pin() {
	targets.Lock()
	w.held = targetLocked(w.id)
	w.held.users++
	targets.Unlock()
}

func (w *targetWriter) unpin() {
	targets.Lock()
	d := w.held
	d.users--
	if d.users == 0 && d.token == 0 {
		delete(targets.byID, w.id)
	}
	w.held = nil
	targets.Unlock()
}

func (w *targetWriter) Lock() {
	w.pin()
	w.held.writer.Lock()
}

func (w *targetWriter) TryLock() bool {
	w.pin()
	if w.held.writer.TryLock() {
		return true
	}
	w.unpin()
	return false
}

func (w *targetWriter) Unlock() {
	w.held.writer.Unlock()
	w.unpin()
}

// A selection can wait for both the writer and the pane, or outlive a
// caller in an API command. Carry its original owner through those waits.
type dispatchKey struct{}

type dispatchToken struct {
	id    string
	token uint64
}

// Select while the session is still installed. A caller holding a stale
// session cannot borrow a replacement's token just because its ID matches.
func (e *Engine) selectTarget(ctx context.Context, s *sess) (context.Context, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.sessions[s.id] != s || s.ctx.Err() != nil {
		return ctx, false
	}
	id := s.id
	targets.Lock()
	token := targetLocked(id).token
	targets.Unlock()
	return context.WithValue(ctx, dispatchKey{}, dispatchToken{id, token}), true
}

func currentTarget(ctx context.Context, id string) bool {
	selected, ok := ctx.Value(dispatchKey{}).(dispatchToken)
	if !ok {
		return true // Non-prompt typing, e.g. a mode change.
	}
	targets.Lock()
	defer targets.Unlock()
	d := targets.byID[id]
	return d != nil && selected.id == id && selected.token == d.token
}
