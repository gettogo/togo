// Package daemon runs the long-lived helper process that owns the unix
// socket, proxies `togo serve --stdio` to it, and installs it as a per-user
// launchd or systemd service.
package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"sync"

	"github.com/gettogo/togo/helper/internal/rpc"
	"github.com/gettogo/togo/helper/internal/sockd"
)

// Config is what Run needs to serve one TOGO_HOME.
type Config struct {
	// Home is TOGO_HOME; the socket and lock live in its run directory.
	Home string
	// Build makes the handler. It runs after the socket is bound, because
	// building can take seconds (it asks the login shell for PATH) and a
	// serve that just started the daemon gives up if the socket is not
	// there in time.
	Build func(ctx context.Context) (rpc.Handler, error)
	Info  rpc.HelperInfo
	// Daemon serves local.shutdown and counts what a restart waits for.
	// Nil means local.shutdown is not served.
	Daemon *Daemon
	// Logf receives diagnostics. Nil drops them.
	Logf func(format string, args ...any)
	// Drain, when set, runs once the daemon stops accepting connections and
	// before it closes the ones it serves, so what is still owed to them
	// (a commit's reply, the events up to it) reaches them. It must be
	// bounded: the connections wait for it.
	Drain func()
	// Interrupt, when set, runs once the connections are closed, before Run
	// waits for the requests they made: it ends the work a request waits for
	// without a context of its own. It must not wait.
	Interrupt func()
	// Finish, when set, runs once Run has stopped serving (the socket is
	// closed and every connection has ended) and before it lets go of the
	// lock and the pid file: what the daemon still writes on its way out
	// (queued hooks, the open approvals) is written before another daemon
	// can start. It must be bounded (exit.go).
	Finish func()
}

// SocketPath returns the daemon socket for a TOGO_HOME.
func SocketPath(home string) string {
	return filepath.Join(home, "run", "togo.sock")
}

// LockPath returns the file a running daemon holds locked.
func LockPath(home string) string {
	return filepath.Join(home, "run", "daemon.lock")
}

// PIDPath returns the file holding the pid of the daemon that holds the
// lock. It is meaningful only while the lock is held.
func PIDPath(home string) string {
	return filepath.Join(home, "run", "daemon.pid")
}

// ErrRunning is returned by Run when another daemon holds the lock for the
// same TOGO_HOME.
var ErrRunning = errors.New("daemon already running")

// Run serves cfg.Handler on the TOGO_HOME socket until ctx is cancelled,
// then stops accepting, closes open connections and removes the socket. It
// also stops when cfg.Daemon is asked to shut down and nothing is pending,
// and then returns ErrShutdown.
// The lock is taken before the socket is bound so a second daemon fails on
// the lock and never touches the first one's socket.
func Run(ctx context.Context, cfg Config) error {
	release, err := sockd.Lock(LockPath(cfg.Home))
	if errors.Is(err, sockd.ErrLocked) {
		return ErrRunning
	}
	if err != nil {
		return fmt.Errorf("daemon lock: %w", err)
	}
	defer release()
	pidFile := PIDPath(cfg.Home)
	if err := os.WriteFile(pidFile, []byte(strconv.Itoa(os.Getpid())+"\n"), 0o600); err != nil {
		return fmt.Errorf("daemon pid file: %w", err)
	}
	defer os.Remove(pidFile)

	ln, err := sockd.Listen(SocketPath(cfg.Home))
	if err != nil {
		return fmt.Errorf("daemon listen: %w", err)
	}
	return runListener(ctx, cfg, ln)
}

func runListener(ctx context.Context, cfg Config, ln net.Listener) error {
	logf := cfg.Logf
	if logf == nil {
		logf = func(string, ...any) {}
	}
	logf("daemon: listening")
	pending := newPendingHandler()
	var handler rpc.Handler = pending
	if d := cfg.Daemon; d != nil {
		d.logf = logf
		defer d.stop()
		handler = d.wrap(pending)
	}
	built := make(chan error, 1)
	go func() {
		h, err := cfg.Build(ctx)
		if err == nil {
			// The daemon is back: a serve that waits during a later
			// restart begins its own wait.
			os.Remove(waitPath(cfg.Home))
			pending.set(h)
		} else {
			pending.fail()
		}
		built <- err
	}()

	var (
		mu     sync.Mutex
		conns  = map[net.Conn]struct{}{}
		closed bool
		wg     sync.WaitGroup
	)
	// serving ends for every request at a shutdown, before Interrupt lets
	// go of what a request waited for: it then goes no further.
	serving, endServing := context.WithCancel(ctx)
	defer endServing()
	// A stop request only wakes Accept. Mark the listener closed first
	// so the loop can distinguish shutdown from an accept failure.
	stopAccepting := func() {
		mu.Lock()
		defer mu.Unlock()
		if !closed {
			closed = true
			ln.Close()
		}
	}
	stop := context.AfterFunc(ctx, stopAccepting)
	defer stop()
	var restarting bool
	if d := cfg.Daemon; d != nil {
		go func() {
			select {
			case <-d.Exit():
				mu.Lock()
				restarting = true
				mu.Unlock()
				logf("daemon: nothing pending, stopping for restart")
				stopAccepting()
			case <-d.stopped:
			}
		}()
	}
	var buildErr error
	go func() {
		if err := <-built; err != nil && ctx.Err() == nil {
			mu.Lock()
			buildErr = fmt.Errorf("daemon build: %w", err)
			mu.Unlock()
			stopAccepting()
		}
	}()

	var acceptErr error
	for {
		c, err := ln.Accept()
		if err != nil {
			mu.Lock()
			wasClosed := closed
			mu.Unlock()
			if !wasClosed && ctx.Err() == nil {
				acceptErr = fmt.Errorf("daemon accept: %w", err)
			}
			break
		}
		mu.Lock()
		if closed {
			mu.Unlock()
			c.Close()
			break
		}
		conns[c] = struct{}{}
		mu.Unlock()
		wg.Go(func() {
			defer func() {
				mu.Lock()
				delete(conns, c)
				mu.Unlock()
				c.Close()
			}()
			if err := rpc.Serve(serving, c, c, handler, cfg.Info); err != nil && serving.Err() == nil {
				logf("daemon: connection: %v", err)
			}
		})
	}
	// The accept loop owns the entire shutdown, even on an unexpected
	// accept error. With no clients left, wg.Wait alone would let Finish
	// close the workspace while Drain was still using it.
	stopAccepting()
	if cfg.Drain != nil {
		cfg.Drain()
	}
	mu.Lock()
	for c := range conns {
		c.Close()
	}
	mu.Unlock()
	endServing()
	if cfg.Interrupt != nil {
		cfg.Interrupt()
	}
	wg.Wait()
	if cfg.Finish != nil {
		cfg.Finish()
	}
	logf("daemon: stopped")
	mu.Lock()
	defer mu.Unlock()
	if buildErr != nil {
		return buildErr
	}
	if acceptErr == nil && restarting {
		return ErrShutdown
	}
	return acceptErr
}

// pendingHandler holds calls until the real handler is built. hello is
// answered by rpc.Serve without a handler, so clients connect and greet
// at once and only their first method call waits. A failed build fails
// the waiting calls; otherwise their connections never finish and Run
// never returns.
type pendingHandler struct {
	ready  chan struct{}
	failed chan struct{}
	h      rpc.Handler
}

func newPendingHandler() *pendingHandler {
	return &pendingHandler{ready: make(chan struct{}), failed: make(chan struct{})}
}

func (p *pendingHandler) fail() { close(p.failed) }

func (p *pendingHandler) set(h rpc.Handler) {
	p.h = h
	close(p.ready)
}

func (p *pendingHandler) Handle(ctx context.Context, method string, params json.RawMessage) (any, *rpc.Error) {
	select {
	case <-p.ready:
		return p.h.Handle(ctx, method, params)
	case <-p.failed:
		return nil, rpc.NewError(rpc.CodeInternal, nil)
	case <-ctx.Done():
		return nil, rpc.NewError(rpc.CodeInternal, nil)
	}
}
