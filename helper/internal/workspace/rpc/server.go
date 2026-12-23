// Package rpc serves the workspace stream: workspace.open, read, follow and
// command, on a stream whose hello negotiated workspace.v1. It speaks for
// the store and adds nothing to it: every answer is a stored record, every
// command goes to the store's single writer, and the order of commands from
// all streams is the order the store commits them.
//
// Each stream holds a bounded share of the daemon. A read or a follower
// never holds up a command, a slow or silent client never slows the store
// or another client, and no frame is larger than the smaller of the two
// sides' limits.
package rpc

import (
	"context"
	"encoding/json"
	"sync"
	"time"

	jsonrpc "github.com/gettogo/togo/helper/internal/rpc"
	"github.com/gettogo/togo/helper/internal/wire"
	"github.com/gettogo/togo/helper/internal/wire/workspace"
	"github.com/gettogo/togo/helper/internal/workspace/store"
)

// EnvSwitch turns the workspace stream on for a daemon when set to 1. It is
// off by default: until something delivers work to agents, a real install
// has no conversations to show.
const EnvSwitch = "TOGO_WORKSPACE"

// Methods are the calls a negotiated stream may make.
var Methods = []string{wire.MethodWorkspaceOpen, wire.MethodWorkspaceRead, wire.MethodWorkspaceFollow, wire.MethodWorkspaceCommand}

// principal is who every command is from. The daemon's socket admits only
// the user who runs it, so all of that user's devices are one principal,
// and a command retried over a new connection keeps its identity.
const principal = "owner"

// Bounds per stream and on the daemon's way out. Variables so tests can
// shorten them.
var (
	// writeStall is how long one frame may wait for a client to read
	// before its stream is closed. A 1 MiB frame over a slow mobile link
	// takes well under a minute.
	writeStall = 2 * time.Minute
	// commitWait bounds one command, past the store's own busy timeout.
	commitWait = 15 * time.Second
	// readRetry and readRetries bound a follower whose reads fail.
	readRetry   = time.Second
	readRetries = 10
)

const (
	// inFlight bounds the calls one stream has open at once, maxReads the
	// reads among them that run. Further reads wait their turn in order.
	// One slot stays free for Stop when ordinary calls fill the stream.
	inFlight = 64
	maxReads = 8
	// maxQueuedReads bounds the reads running and waiting on one stream.
	// It leaves part of inFlight to commands, so a stream full of reads
	// still reads the stop behind them.
	maxQueuedReads = inFlight - maxReads
)

// Options configures a Server.
type Options struct {
	// Logf receives diagnostics. They name methods, views and error
	// classes, never conversation text, commands or paths.
	Logf func(format string, args ...any)
	// Routes are the agents and routes the host can deliver to. Empty
	// until something delivers work.
	Routes []workspace.Route
	// OnRead, when set, is told the conversation whose messages a client
	// reads, so its history is read before others. It must not block.
	OnRead func(conversationID string)
}

// Server serves the workspace to every negotiated stream of one daemon.
type Server struct {
	logf   func(format string, args ...any)
	routes []workspace.Route
	onRead func(conversationID string)

	mu        sync.Mutex
	st        *store.Store
	delivery  Delivery
	closing   bool
	streams   map[*jsonrpc.Conn]*stream
	commands  sync.WaitGroup
	followers sync.WaitGroup
}

// New returns a Server without a store; it offers nothing until Attach.
func New(o Options) *Server {
	logf := o.Logf
	if logf == nil {
		logf = func(string, ...any) {}
	}
	routes := o.Routes
	if routes == nil {
		routes = []workspace.Route{}
	}
	return &Server{logf: logf, routes: routes, onRead: o.OnRead, streams: map[*jsonrpc.Conn]*stream{}}
}

// Attach serves st from now on. Streams opened on an earlier store answer
// epoch_changed: their cursors and receipts belong to another history.
func (s *Server) Attach(st *store.Store) {
	s.AttachDelivery(st, nil)
}

// AttachDelivery publishes the store and its command route together.
func (s *Server) AttachDelivery(st *store.Store, d Delivery) {
	s.mu.Lock()
	s.delivery = d
	s.st = st
	s.mu.Unlock()
}

// Available reports whether hello may offer the stream: a store is open
// and the daemon is not on its way out.
func (s *Server) Available() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.st != nil && !s.closing
}

// Optional is the hello entry for the stream.
func (s *Server) Optional() jsonrpc.Optional {
	return jsonrpc.Optional{Name: wire.CapWorkspace, Methods: Methods, Available: s.Available, MaxInFlight: inFlight, Schedule: s.scheduleCommand,
		Queued: []string{wire.MethodWorkspaceRead}, MaxRunning: maxReads, MaxQueued: maxQueuedReads}
}

// Wrap serves the workspace methods and passes every other call to next.
func (s *Server) Wrap(next jsonrpc.Handler) jsonrpc.Handler {
	return handler{s, next}
}

type handler struct {
	s    *Server
	next jsonrpc.Handler
}

func (h handler) Handle(ctx context.Context, method string, params json.RawMessage) (any, *jsonrpc.Error) {
	switch method {
	case wire.MethodWorkspaceOpen, wire.MethodWorkspaceRead, wire.MethodWorkspaceFollow, wire.MethodWorkspaceCommand:
		return h.s.Handle(ctx, method, params)
	}
	return h.next.Handle(ctx, method, params)
}

// Handle serves one workspace call. A stream that did not negotiate the
// capability gets method not found, as for any method it never heard of.
func (s *Server) Handle(ctx context.Context, method string, params json.RawMessage) (any, *jsonrpc.Error) {
	conn := jsonrpc.ConnFrom(ctx)
	if !conn.Negotiated(wire.CapWorkspace) {
		return nil, jsonrpc.NewError(jsonrpc.CodeMethodNotFound, nil)
	}
	st := s.stream(conn)
	if method == wire.MethodWorkspaceOpen {
		return s.open(st, params)
	}
	db, rpcErr := s.bound(st)
	if rpcErr != nil {
		return nil, rpcErr
	}
	switch method {
	case wire.MethodWorkspaceRead:
		return s.read(ctx, st, db, params)
	case wire.MethodWorkspaceFollow:
		return s.follow(ctx, st, db, params)
	default:
		return s.command(ctx, db, params, st.forms, st.place)
	}
}

// stream returns the state for conn, made on its first call and dropped
// when the connection ends.
func (s *Server) stream(conn *jsonrpc.Conn) *stream {
	s.mu.Lock()
	defer s.mu.Unlock()
	if st := s.streams[conn]; st != nil {
		return st
	}
	st := &stream{conn: conn, followTurn: make(chan struct{}, 1)}
	s.streams[conn] = st
	go func() {
		<-conn.Done()
		s.mu.Lock()
		delete(s.streams, conn)
		s.mu.Unlock()
		st.endFollow()
	}()
	return st
}

// bound returns the store a stream opened. A store replaced since then has
// another history, which the client must learn before anything else.
func (s *Server) bound(st *stream) (*store.Store, *jsonrpc.Error) {
	st.mu.Lock()
	db, epoch, opened := st.db, st.epoch, st.opened
	st.mu.Unlock()
	if !opened {
		return nil, jsonrpc.NewError(jsonrpc.CodeNotReady, nil)
	}
	s.mu.Lock()
	current := s.st
	s.mu.Unlock()
	if current != db || current.Epoch() != epoch {
		return nil, conflict(reasonEpochChanged)
	}
	return db, nil
}

// Shutdown stops taking commands and new subscriptions, lets the commands
// already running commit and answer, then lets every follower deliver up
// to the newest commit, so each client holds a cursor it can resume from.
// It returns when that is done or ctx ends. The caller then closes the
// connections and the store.
func (s *Server) Shutdown(ctx context.Context) {
	s.mu.Lock()
	s.closing = true
	streams := make([]*stream, 0, len(s.streams))
	for _, st := range s.streams {
		streams = append(streams, st)
	}
	s.mu.Unlock()
	if !wait(ctx, &s.commands) {
		s.logf("workspace: commands still running at shutdown")
	}
	for _, st := range streams {
		st.drainFollow()
	}
	if !wait(ctx, &s.followers) {
		s.logf("workspace: followers still writing at shutdown")
	}
}

// Close closes the store. Call it once no stream is served any more.
func (s *Server) Close() error {
	s.mu.Lock()
	st := s.st
	s.st = nil
	s.closing = true
	s.mu.Unlock()
	if st == nil {
		return nil
	}
	return st.Close()
}

func wait(ctx context.Context, wg *sync.WaitGroup) bool {
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
		return true
	case <-ctx.Done():
		return false
	}
}

// admit counts a command or a follower against shutdown, unless shutdown
// has begun.
func (s *Server) admit(wg *sync.WaitGroup) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closing {
		return false
	}
	wg.Add(1)
	return true
}
