package rpc

import (
	"context"
	"encoding/json"
	"errors"
	"runtime/debug"
	"sync"
	"time"

	jsonrpc "github.com/gettogo/togo/helper/internal/rpc"
	"github.com/gettogo/togo/helper/internal/wire"
	"github.com/gettogo/togo/helper/internal/wire/workspace"
	"github.com/gettogo/togo/helper/internal/workspace/store"
)

// The reasons a subscription ends with a reset. Both send the client to a
// new snapshot; neither hands it a cursor, which for frame_limit would only
// lead back into the same oversized span.
const (
	resetFrameLimit    = "frame_limit"
	resetCursorExpired = "cursor_expired"
)

// idleHook, when set by a test, runs as a follower that has delivered
// everything is about to wait.
var idleHook func()

// follower delivers one stream's subscription. It pulls from the store at
// its own cursor rather than being pushed to, so it holds at most one
// batch, never larger than a frame, and a client that reads slowly only receives later, larger
// batches: the store and every other client go on at their own pace. A
// client that stops reading altogether loses its stream to the write
// stall, and the last event it received is a cursor it can resume from.
type follower struct {
	srv      *Server
	db       *store.Store
	conn     *jsonrpc.Conn
	maxFrame int
	forms    bool
	place    bool
	cursor   string
	// first is the batch read when the follow was confirmed, and
	// firstTooLarge says that batch could not fit a frame.
	first         *workspace.Event
	firstTooLarge bool

	stop, drain, done chan struct{}
	stopOnce          sync.Once
	drainOnce         sync.Once
	started           bool
}

// follow confirms a cursor, then replays everything after it and goes on
// live with no gap: delivery is by cursor, not by wake-up. A second follow
// on the stream replaces the first once that one has stopped writing.
func (s *Server) follow(ctx context.Context, st *stream, db *store.Store, params json.RawMessage) (any, *jsonrpc.Error) {
	var p workspace.Follow
	if !presentAndSet(params, "after") || !decodeStrict(params, &p) || p.After == "" {
		return nil, invalid("follow takes after")
	}
	// One follow at a time replaces the subscription, and holds its turn
	// until its confirmation is out: the follower starts only then, so no
	// event precedes it, and a second follow cannot start a second one.
	select {
	case st.followTurn <- struct{}{}:
	case <-st.conn.Done():
		return nil, internal()
	case <-ctx.Done():
		return nil, internal()
	}
	var started *follower
	release := func(written bool) {
		if written && started != nil {
			started.start()
		}
		<-st.followTurn
	}
	if !jsonrpc.AfterReply(ctx, release) {
		defer release(false)
	}
	st.endFollow()
	if !s.Available() {
		return nil, internal()
	}
	f := &follower{
		srv: s, db: db, conn: st.conn, maxFrame: st.frame(), forms: st.forms, place: st.place, cursor: p.After,
		stop: make(chan struct{}), drain: make(chan struct{}), done: make(chan struct{}),
	}
	first, err := f.read(ctx)
	switch {
	case errors.Is(err, store.ErrBatchTooLarge):
		// The cursor is good; what follows it is not deliverable. The
		// client hears so right after the confirmation.
		f.firstTooLarge = true
	case err != nil:
		return nil, s.storeError("follow", err)
	}
	f.first = first
	st.mu.Lock()
	st.follower = f
	st.mu.Unlock()
	started = f
	return workspace.Follow{After: p.After}, nil
}

// endFollow stops the stream's subscription and waits until it has
// written its last frame.
func (st *stream) endFollow() {
	st.mu.Lock()
	f := st.follower
	st.follower = nil
	st.mu.Unlock()
	if f != nil {
		f.end()
	}
}

func (st *stream) drainFollow() {
	st.mu.Lock()
	f := st.follower
	st.mu.Unlock()
	if f != nil {
		f.drainOnce.Do(func() { close(f.drain) })
	}
}

func (f *follower) start() {
	f.srv.mu.Lock()
	ok := !f.srv.closing
	select {
	case <-f.stop:
		ok = false
	case <-f.conn.Done():
		// No follower outlives its connection.
		ok = false
	default:
	}
	if ok {
		f.started = true
		f.srv.followers.Add(1)
	}
	f.srv.mu.Unlock()
	if ok {
		go f.run()
	}
}

func (f *follower) end() {
	f.stopOnce.Do(func() { close(f.stop) })
	f.srv.mu.Lock()
	started := f.started
	f.srv.mu.Unlock()
	if started {
		<-f.done
	}
}

func (f *follower) run() {
	defer f.srv.followers.Done()
	defer close(f.done)
	defer func() {
		// One subscription's fault ends that subscription only; its client
		// is sent to a new snapshot.
		if r := recover(); r != nil {
			f.srv.logf("workspace: follower panicked: %v\n%s", r, debug.Stack())
			f.reset(resetCursorExpired)
		}
	}()
	if f.firstTooLarge {
		f.reset(resetFrameLimit)
		return
	}
	ev := f.first
	f.first = nil
	failures := 0
	for {
		if ev != nil && !f.deliver(*ev) {
			return
		}
		// Taken before the read, so a commit after it wakes the wait below.
		changed := f.db.Changed()
		select {
		case <-f.stop:
			return
		default:
		}
		var err error
		ev, err = f.read(context.Background())
		switch {
		case errors.Is(err, store.ErrCursorExpired):
			f.reset(resetCursorExpired)
			return
		case errors.Is(err, store.ErrBatchTooLarge):
			f.reset(resetFrameLimit)
			return
		case err != nil:
			if failures++; failures == 1 {
				f.srv.logf("workspace: follower cannot read the store; retrying")
			}
			if failures > readRetries {
				f.reset(resetCursorExpired)
				return
			}
			ev = nil
			select {
			case <-time.After(readRetry):
				continue
			case <-f.stop:
				return
			}
		}
		failures = 0
		if ev != nil {
			continue
		}
		if idleHook != nil {
			idleHook()
		}
		select {
		case <-changed:
		case <-f.drain:
			// A commit may have come since the read; it goes out first.
			select {
			case <-changed:
			default:
				return
			}
		case <-f.stop:
			return
		case <-f.conn.Done():
			return
		}
	}
}

// read takes everything after the cursor as one batch, sized so the store
// stops building it as soon as it could not fit the frame.
func (f *follower) read(ctx context.Context) (*workspace.Event, error) {
	return f.db.Follow(ctx, store.FollowRequest{After: f.cursor, Forms: f.forms, Place: f.place, MaxBytes: f.maxFrame - notifyWrap - batchSlack})
}

// batchSlack leaves room around a batch's records for its two cursors.
const batchSlack = 512

// deliver writes one batch whole, or ends the subscription with a reset
// when it cannot fit a frame. It reports whether to go on.
func (f *follower) deliver(ev workspace.Event) bool {
	b, err := json.Marshal(ev)
	if err != nil || len(b)+notifyWrap > f.maxFrame {
		f.reset(resetFrameLimit)
		return false
	}
	if f.conn.Notify(wire.MethodWorkspaceEvent, json.RawMessage(b)) != nil {
		return false
	}
	f.cursor = ev.Cursor
	return true
}

func (f *follower) reset(reason string) {
	_ = f.conn.Notify(wire.MethodWorkspaceEvent, workspace.Reset{Reset: reason})
}
