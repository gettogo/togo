package engine

import (
	"context"
	"slices"
	"sync"
)

// A dispatcher belongs to a physical session across conversations.
// The legacy engine owns it unless a workspace route is installed.
// Every transfer and retirement invalidates the previous selection.
type targetDispatcher struct {
	writer    sync.Mutex
	target    *PromptTarget
	fence     *PromptTarget
	checkLine bool
	token     uint64
	users     int // waiting or holding the writer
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
		d.target = nil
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
	id                string
	token             uint64
	endpoint          context.Context
	sameChat          func() bool
	target            *PromptTarget
	fenced, checkLine bool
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
	d := targetLocked(id)
	selected := dispatchToken{id: id, token: d.token, endpoint: s.ctx, target: d.target, fenced: d.fence != nil, checkLine: d.checkLine}
	targets.Unlock()
	return context.WithValue(ctx, dispatchKey{}, selected), true
}

func currentTarget(ctx context.Context, id string) bool {
	selected, ok := ctx.Value(dispatchKey{}).(dispatchToken)
	if !ok {
		return true // Non-prompt typing, e.g. a mode change.
	}
	return selected.endpoint.Err() == nil && selected.owns(id) &&
		(selected.sameChat == nil || selected.sameChat())
}

func (selected dispatchToken) owns(id string) bool {
	targets.Lock()
	defer targets.Unlock()
	d := targets.byID[id]
	return d != nil && selected.id == id && selected.token == d.token
}

// A mode change can replace the adapter while a prompt waits for the
// writer. Only before the first write, resume on the new endpoint if
// both the owner and the chat survived. Never renew an old owner's token.
func (e *Engine) resumeSend(ctx context.Context, old *sess, gen uint64, epoch string) (context.Context, *sess, uint64, error) {
	selected := ctx.Value(dispatchKey{}).(dispatchToken)
	if !selected.owns(old.id) {
		return ctx, nil, 0, errNotSent
	}
	old.mu.Lock()
	conv, moved := old.conv, old.convGen != gen
	old.mu.Unlock()
	if moved {
		return ctx, nil, 0, errNotSent
	}
	next, err := e.served(ctx, old.id)
	if err != nil {
		return ctx, nil, 0, err
	}
	next.mu.Lock()
	defer next.mu.Unlock()
	if next.ad.Adapter.Adapter != old.ad.Adapter.Adapter || next.convGen != 0 || e.log.Epoch(old.id) != epoch {
		return ctx, nil, 0, errNotSent
	}
	if conv != "" {
		current := next.conv
		if current == "" {
			// Until the first record, only a relaunch explicitly resuming
			// this chat can use its carried name. A bare launch can start a
			// new chat while the old name is still carried.
			argv, _ := e.relaunchedArgv(old.id)
			if !slices.Contains(argv, conv) {
				return ctx, nil, 0, errNotSent
			}
			current = e.convCarry.peek(old.id)
		}
		if current != conv {
			return ctx, nil, 0, errNotSent
		}
	}
	// If the first record names another chat while the prompt waits
	// for the pane, check the log again at the write itself.
	selected.sameChat = func() bool { return e.log.Epoch(old.id) == epoch }
	selected.endpoint = next.ctx
	return context.WithValue(ctx, dispatchKey{}, selected), next, next.convGen, nil
}
