package main

import (
	"context"
	"errors"
	"fmt"
	"github.com/gettogo/togo/helper/internal/logfile"
	"io"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/gettogo/togo/helper/internal/awake"
	"github.com/gettogo/togo/helper/internal/daemon"
	"github.com/gettogo/togo/helper/internal/rpc"
	"github.com/gettogo/togo/helper/internal/sockd"
	"github.com/gettogo/togo/helper/internal/state"
	"github.com/gettogo/togo/helper/internal/wire"
	wsrpc "github.com/gettogo/togo/helper/internal/workspace/rpc"
	"github.com/gettogo/togo/helper/internal/workspace/terminal"
)

func init() {
	register("daemon", func(ctx context.Context, args []string, _ map[string]string, _ io.Reader, stdout, stderr io.Writer) int {
		if len(args) > 0 && args[0] == "restart" {
			return runDaemonRestart(ctx, args[1:], stdout, stderr)
		}
		return runDaemon(ctx, args, stderr)
	})
	addUsage("  daemon                                        run the helper daemon in the foreground")
	addUsage("  daemon restart [--when-idle]                  restart the daemon once no approval is pending")
}

// awakeTestEnv, when set, makes the daemon report keeping awake as
// unsupported and touch no power state. The end-to-end tests set it.
const awakeTestEnv = "TOGO_TEST_AWAKE_OFF"

// hostAwake returns the OS side of keeping this machine awake.
var hostAwake = func() awake.Config {
	if os.Getenv(awakeTestEnv) != "" {
		return awake.Config{}
	}
	return awake.ForHost(runtime.GOOS, os.Getpid())
}

// runDaemon serves the unix socket until SIGINT or SIGTERM, or until
// local.shutdown finds nothing pending, when it exits with
// daemon.ExitUpgrade. Diagnostics go to stderr, which launchd, systemd and
// serve's detached start all point at the daemon log.
func runDaemon(ctx context.Context, args []string, stderr io.Writer) int {
	if len(args) > 0 {
		return usageError(stderr, fmt.Errorf("daemon takes no arguments other than restart"))
	}
	home, err := state.Home()
	if err != nil {
		return fail(stderr, err)
	}
	logger := log.New(stderr, "", log.LstdFlags)
	// launchd and serve's detached start append to log/daemon.log forever;
	// keep it private and bounded.
	logfile.Keep(ctx, filepath.Join(home, "log", "daemon.log"), logfile.MaxSize, time.Hour, logger.Printf)
	info, err := helperInfo(daemonCapabilities)
	if err != nil {
		return fail(stderr, err)
	}
	info.Concurrent = daemon.Concurrent
	// The workspace stream is offered only while its store is open, and
	// only when switched on. A conversation a client reads has its
	// history read before the others.
	var readFirst atomic.Pointer[func(string)]
	workspace := wsrpc.New(wsrpc.Options{Logf: logger.Printf, OnRead: func(id string) {
		if f := readFirst.Load(); f != nil {
			(*f)(id)
		}
	}})
	info.Optional = append(info.Optional, rpc.Optional{Name: wire.CapCallPlace})
	if workspaceOn() {
		info.Optional = append(info.Optional, workspace.Optional())
	}
	exe, err := executable()
	if err != nil {
		return fail(stderr, err)
	}
	// Taps name the path that survives upgrades, so a tap tmux restarts
	// after brew removed this version's directory still finds a binary.
	tapPath := daemon.StableExecutable(exe)
	d := daemon.New()
	// The daemon exits as soon as Run returns, so the awake service is
	// shut down here rather than left to its own goroutine: the hold and
	// any disablesleep must be released on SIGINT and SIGTERM.
	var (
		mu           sync.Mutex
		built        *daemon.Components
		finish       func(hurry <-chan struct{})
		finishing    atomic.Bool
		terminals    *terminal.Terminal
		stopDelivery func()
	)
	sig := make(chan os.Signal, 2)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(sig)
	hurry := hurryOn(sig, &finishing)
	hostAwake := hostAwake()
	err = daemon.Run(ctx, daemon.Config{
		Home:   home,
		Daemon: d,
		Build: func(ctx context.Context) (rpc.Handler, error) {
			h, err := newAPI(ctx, home)
			if err != nil {
				return nil, err
			}
			state.PersistLoginShell(home)
			state.WarmLoginPath(ctx, logger.Printf)
			c, err := daemon.Compose(h, daemon.ComposeOptions{Home: home, TogoPath: tapPath, Awake: &hostAwake, Logf: logger.Printf})
			if err != nil {
				return nil, err
			}
			d.SetPending(c.PendingApprovals)
			// Watching starts before any session is served, so the store
			// gets every session's chat from its start.
			var term *terminal.Terminal
			if workspaceOn() {
				term = c.WatchTerminals()
			}
			stop := c.Start(ctx)
			mu.Lock()
			built, finish = c, stop
			mu.Unlock()
			if workspaceOn() {
				if st, err := openWorkspace(ctx, home); err != nil {
					logger.Printf("daemon: workspace unavailable: %s", workspaceProblem(err))
					c.StopWatchingTerminals(term)
				} else {
					term.Attach(st)
					first := func(id string) { c.ReadFirst(term, id) }
					readFirst.Store(&first)
					delivery := c.Deliver(ctx, st, term)
					workspace.AttachDelivery(st, delivery)
					logger.Printf("daemon: workspace store opened, workspace stream offered")
					mu.Lock()
					terminals = term
					stopDelivery = delivery.Close
					mu.Unlock()
				}
			}
			if stopDelivery == nil {
				// No workspace writer will own these terminals this time.
				retired := retireLegacyQueues(ctx, c.API.Sessions.Tmux.RetireQueues, logger.Printf)
				unfollow := c.ServeStreams()
				mu.Lock()
				stopDelivery = func() { unfollow(); retired() }
				mu.Unlock()
			}
			return workspace.Wrap(c.Handler()), nil
		},
		Info: info,
		Logf: logger.Printf,
		// Commands already committing answer, and followers receive every
		// commit, before the streams close; their cursors stay good for
		// the next daemon, which keeps the store's epoch.
		Drain: func() {
			ctx, cancel := context.WithTimeout(context.Background(), workspaceDrainWait)
			defer cancel()
			workspace.Shutdown(ctx)
		},
		Interrupt: func() {
			mu.Lock()
			c := built
			mu.Unlock()
			if c != nil {
				c.Harness.StopLaunches()
			}
		},
		// No connection is served any more, and the lock is still held:
		// the accepted hooks are read and stored and the open approvals
		// written before another daemon can start.
		Finish: func() {
			finishing.Store(true)
			mu.Lock()
			f, term, c, stop := finish, terminals, built, stopDelivery
			mu.Unlock()
			if stop != nil {
				stop()
			}
			// Stop the watcher before the remaining services: what stopping the services closes is
			// not the agents' word. What it has not written yet is read again
			// from the agents' records by the next daemon.
			if term != nil {
				c.StopWatchingTerminals(term)
			}
			if f != nil {
				f(hurry)
			}
			// No stream is served any more and the daemon lock is still
			// held, so the next daemon finds the store closed.
			if err := workspace.Close(); err != nil {
				logger.Printf("daemon: closing the workspace store failed")
			}
		},
	})
	mu.Lock()
	if built != nil {
		built.Awake.Shutdown(context.WithoutCancel(ctx))
	}
	mu.Unlock()
	// Exit 0 so launchd (KeepAlive unless SuccessfulExit) and systemd
	// (Restart=on-failure) do not keep relaunching a daemon that lost to
	// one serve already started.
	if errors.Is(err, daemon.ErrRunning) {
		fmt.Fprintln(stderr, "togo: a daemon is already running for this TOGO_HOME")
		return exitOK
	}
	if errors.Is(err, daemon.ErrShutdown) {
		return daemon.ExitUpgrade
	}
	if err != nil {
		return fail(stderr, err)
	}
	return exitOK
}

// Restart waits: how long a restart waits for pending approvals when it
// was not told to leave it to the daemon, how long for the daemon to exit
// once idle, and how long for the service manager to start it again.
// Variables so tests can shorten them.
var (
	restartPendingWait = 10 * time.Minute
	// The daemon keeps its lock through its exit steps, up to 9 s
	// (daemon/exit.go), so its exit is waited for past those.
	restartExitWait    = 15 * time.Second
	restartServiceWait = 15 * time.Second
	restartStartWait   = daemon.StartWait
)

func runDaemonRestart(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("daemon restart")
	whenIdle := fs.Bool("when-idle", false, "return at once and let the daemon restart when nothing is pending")
	positional, err := parseArgs(fs, args)
	if err != nil {
		return usageError(stderr, err)
	}
	if len(positional) > 0 {
		return usageError(stderr, fmt.Errorf("daemon restart takes no arguments"))
	}
	home, err := state.Home()
	if err != nil {
		return fail(stderr, err)
	}
	if err := restartDaemon(ctx, home, wire.ShutdownRestart, *whenIdle, stdout); err != nil {
		return fail(stderr, err)
	}
	return exitOK
}

// restartDaemon asks the daemon for home to exit once no approval or ask is
// pending, then makes sure a daemon runs again. With whenIdle it returns as
// soon as the daemon has agreed to wait; otherwise it waits up to
// restartPendingWait. No daemon running is not an error.
func restartDaemon(ctx context.Context, home, reason string, whenIdle bool, stdout io.Writer) error {
	socket := daemon.SocketPath(home)
	// Before the daemon stops: a unit written by an older helper lets
	// systemd end every session along with it.
	if svc, err := userService(); err == nil {
		if err := svc.Refresh(ctx); err != nil {
			fmt.Fprintf(stdout, "Could not update the login service: %v\n", err)
		}
	}
	if !daemonRunning(home) {
		fmt.Fprintln(stdout, "No daemon is running; the next connection starts one")
		return nil
	}
	watch, err := daemon.BeginShutdown(ctx, socket, wire.ShutdownParams{Reason: reason, When: wire.ShutdownIdle})
	if err != nil {
		return fmt.Errorf("restart: %w", err)
	}
	defer watch.Close()
	res := watch.Result
	wait := restartExitWait
	if res.Deferred {
		fmt.Fprintf(stdout, "Restart waits for %s\n", pendingApprovals(res.Pending))
		if whenIdle {
			return nil
		}
		wait = restartPendingWait
	}
	waitCtx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	if err := watch.Wait(waitCtx); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if res.Deferred && errors.Is(err, context.DeadlineExceeded) {
			fmt.Fprintln(stdout, "Still waiting; the daemon restarts once they are answered")
			return nil
		}
		return fmt.Errorf("restart: waiting for the daemon to stop: %w", err)
	}
	if err := waitRestartBoundary(waitCtx, home); err != nil {
		return fmt.Errorf("restart: waiting for daemon cleanup: %w", err)
	}
	if err := ensureDaemon(ctx, home); err != nil {
		return fmt.Errorf("restart: %w", err)
	}
	fmt.Fprintln(stdout, "Restarted")
	return nil
}

func pendingApprovals(n int) string {
	if n == 1 {
		return "1 pending approval"
	}
	return fmt.Sprintf("%d pending approvals", n)
}

// daemonRunning reports whether a daemon holds the lock for home.
func daemonRunning(home string) bool {
	release, err := sockd.Lock(daemon.LockPath(home))
	if err == nil {
		release()
		return false
	}
	return errors.Is(err, sockd.ErrLocked)
}

// waitRestartBoundary runs after the original daemon has closed its shutdown
// connection and listener. Wait for its lock to be released before spawning a
// daemon, or for the service manager's replacement to bind its own listener.
func waitRestartBoundary(ctx context.Context, home string) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !daemonRunning(home) {
			return nil
		}
		if c, err := sockd.Dial(ctx, daemon.SocketPath(home)); err == nil {
			c.Close()
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
}

// ensureDaemon waits for the service manager to start the daemon again when
// the service is loaded, and starts one itself otherwise or when the
// service is slow.
func ensureDaemon(ctx context.Context, home string) error {
	socket := daemon.SocketPath(home)
	if svc, err := userService(); err == nil {
		// A systemd unit that is restarting its daemon is not "active" for
		// the moment between the two (seen on Ubuntu 24.04: the check fell
		// in that gap, a daemon was started here instead, systemd's own
		// lost to it and the unit went inactive, leaving the daemon outside
		// the service). An installed unit is given the time to bring its
		// daemon back, then asked to start it, before one is started here.
		systemd := svc.Manager == daemon.Systemd
		if st, err := svc.Status(ctx); err == nil && st.Installed && (st.Loaded || systemd) {
			if c, err := daemon.Connect(ctx, socket, func() error { return nil }, restartServiceWait); err == nil {
				c.Close()
				return nil
			}
			if systemd {
				if c, err := daemon.Connect(ctx, socket, func() error { return svc.Start(ctx) }, restartStartWait); err == nil {
					c.Close()
					return nil
				}
			}
		}
	}
	c, err := daemon.Connect(ctx, socket, func() error {
		_, err := startDaemon(ctx, home)
		return err
	}, restartStartWait)
	if err != nil {
		return err
	}
	c.Close()
	return nil
}

// Try once before serving. If tmux is slow, keep version 1 available
// and retire the old queue stamps as soon as the server answers. Join
// the retry before the daemon releases its lock to the next helper.
func retireLegacyQueues(parent context.Context, retire func(context.Context) error, logf func(string, ...any)) func() {
	ctx, cancel := context.WithCancel(parent)
	attempt := func() error {
		probe, stop := context.WithTimeout(ctx, time.Second)
		defer stop()
		return retire(probe)
	}
	if err := attempt(); err == nil || ctx.Err() != nil {
		return cancel
	} else {
		logf("daemon: could not retire workspace queues, will retry: %v", err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for delay := 100 * time.Millisecond; ; delay = min(delay*2, 5*time.Second) {
			select {
			case <-ctx.Done():
				return
			case <-time.After(delay):
			}
			if attempt() == nil {
				logf("daemon: retired workspace queues after retry")
				return
			}
		}
	}()
	return func() {
		cancel()
		<-done
	}
}
