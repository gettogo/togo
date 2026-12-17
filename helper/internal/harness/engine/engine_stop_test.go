package engine

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/session"
	"github.com/gettogo/togo/helper/internal/starts"
	"github.com/gettogo/togo/helper/internal/wire"
)

const stopLimit = 2 * time.Second

func within(t *testing.T, what string, done <-chan struct{}) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(stopLimit):
		t.Fatalf("%s took longer than %v", what, stopLimit)
	}
}

func (e *Engine) has(id string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.sessions[id] != nil
}

// slowPath is a login PATH look-up that waits until it is let go or its
// context ends.
type slowPath struct{ entered, release chan struct{} }

func newSlowPath() slowPath {
	return slowPath{entered: make(chan struct{}, 8), release: make(chan struct{})}
}

func (p slowPath) look(ctx context.Context) string {
	p.entered <- struct{}{}
	select {
	case <-p.release:
	case <-ctx.Done():
	}
	return ""
}

func sessionEvent(info session.Session) wire.Event {
	return wire.Event{SessionID: &info.ID, Kind: wire.EventSession, Payload: wire.SessionEvent{Session: info}}
}

// A helper that takes over a session's endpoint looks the session up. When
// that stalls, a caller leaves with its own context, and the stop ends the
// look-up and frees the endpoint for a removal. The endpoint's record stays
// for the next helper.
func TestStopEndsAStalledEndpointRestore(t *testing.T) {
	const id = "s_abcdefghij"
	e := fakeServerEngine(t, "serve")
	if e.EndpointArgs("fakesrv", id, "") == nil {
		t.Fatal("server did not start")
	}
	t.Cleanup(func() { e.Forget(id) })
	info := session.Session{ID: id, Agent: "fakesrv", Managed: true}
	stalled := make(chan struct{}, 8)
	var looks atomic.Int32
	cfg := e.cfg
	cfg.Sessions = recoverySessions(func(ctx context.Context, _ string) (session.Session, error) {
		if looks.Add(1) == 1 {
			return info, nil // the caller's own look-up
		}
		stalled <- struct{}{}
		<-ctx.Done()
		return session.Session{}, ctx.Err()
	})
	next := New(cfg)
	t.Cleanup(next.Stop)
	ctx, cancel := context.WithCancel(t.Context())
	left := make(chan struct{})
	go func() {
		defer close(left)
		if _, err := next.session(ctx, id); !errors.Is(err, context.Canceled) {
			t.Errorf("session = %v, want the caller's cancellation", err)
		}
	}()
	within(t, "reaching the restore", stalled)
	cancel()
	within(t, "leaving the restore", left)
	next.Stop()
	freed := make(chan struct{})
	go func() { defer close(freed); next.endpointOps.lock(id)() }()
	within(t, "ending the restore", freed)
	if next.has(id) {
		t.Fatal("a session built from interrupted look-ups is served")
	}
	if _, err := e.readEndpointRecord(id); err != nil {
		t.Fatalf("the interrupted restore lost the endpoint's record: %v", err)
	}
}

// A wait for another operation on an endpoint ends with its context and
// leaves the holder's turn and the later ones alone.
func TestAnEndpointOperationsWaitEndsWithItsContext(t *testing.T) {
	t.Parallel()
	var ops endpointOperations
	unlock := ops.lock("a")
	ctx, cancel := context.WithCancel(t.Context())
	left := make(chan struct{})
	go func() {
		defer close(left)
		if _, err := ops.lockUntil(ctx, "a"); !errors.Is(err, context.Canceled) {
			t.Errorf("lockUntil = %v", err)
		}
	}()
	waitFor(t, func() bool { ops.mu.Lock(); defer ops.mu.Unlock(); return ops.byID["a"].users == 2 })
	cancel()
	within(t, "leaving the wait", left)
	taken := make(chan struct{})
	go func() { defer close(taken); ops.lock("a")() }()
	select {
	case <-taken:
		t.Fatal("the turn was given away while it was held")
	case <-time.After(50 * time.Millisecond):
	}
	unlock()
	within(t, "taking the next turn", taken)
	if len(ops.byID) != 0 {
		t.Fatal("idle ownership locks accumulated")
	}
}

// A session removed while its look-ups still run is not served once they
// end.
func TestASessionRemovedWhileItIsBuiltStaysRemoved(t *testing.T) {
	path := newSlowPath()
	e := New(Config{TogoHome: t.TempDir(), LoginPath: path.look})
	t.Cleanup(e.Stop)
	info := session.Session{ID: "s_abcdefghij", Agent: "claude", Managed: true, Run: 1}
	observed, removed := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(observed)
		// As the hub delivers it: while the registry holds the id.
		e.starts.Under(info.ID, info.Run, func(starts.Verdict) { e.Observe(sessionEvent(info)) })
	}()
	within(t, "reaching the look-up", path.entered)
	go func() { defer close(removed); e.starts.Forget(info.ID) }()
	time.Sleep(50 * time.Millisecond)
	close(path.release)
	within(t, "the session event", observed)
	within(t, "the removal", removed)
	for end := time.Now().Add(300 * time.Millisecond); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if e.has(info.ID) {
			t.Fatal("the removed session is served")
		}
	}
	if s := e.track(info); s != nil {
		t.Fatal("late word of the removed session installed it again")
	}
}

// A caller that gives up does not undo the build: the session is served
// once its look-ups end.
func TestASessionIsServedAfterItsFirstCallerLeft(t *testing.T) {
	path := newSlowPath()
	const id = "s_abcdefghij"
	info := session.Session{ID: id, Agent: "claude", Managed: true}
	e := New(Config{TogoHome: t.TempDir(), LoginPath: path.look, Sessions: fakeSessions{id: info}})
	t.Cleanup(func() { e.Stop(); e.Unload(id) })
	ctx, cancel := context.WithCancel(t.Context())
	left := make(chan struct{})
	go func() { defer close(left); _, _ = e.session(ctx, id) }()
	within(t, "reaching the look-up", path.entered)
	cancel()
	within(t, "leaving", left)
	close(path.release)
	waitFor(t, func() bool { return e.Serving(id) })
}

// A stop ends the look-ups of a session event, which hold up the hub, and
// serves nothing built from them.
func TestStopEndsTheLookUpsOfASessionEvent(t *testing.T) {
	path := newSlowPath()
	e := New(Config{TogoHome: t.TempDir(), LoginPath: path.look})
	info := session.Session{ID: "s_abcdefghij", Agent: "claude", Managed: true}
	observed := make(chan struct{})
	go func() { defer close(observed); e.Observe(sessionEvent(info)) }()
	within(t, "reaching the look-up", path.entered)
	e.Stop()
	within(t, "the session event", observed)
	if e.has(info.ID) {
		t.Fatal("a session built from interrupted look-ups is served")
	}
}
