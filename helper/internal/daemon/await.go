package daemon

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/gettogo/togo/helper/internal/sockd"
)

// ServeWait bounds how long serve waits for a daemon that is restarting.
// It covers a daemon's way out after its socket closes (2 s for the
// workspace streams, then the exit steps' 9 s, exit.go) and leaves 14 s
// for the next one to start, more than the 10 s launchd can put between
// two starts of a job.
const ServeWait = 25 * time.Second

// startAgain is the pause before a second request to start a daemon; it
// doubles with each one, so a daemon that keeps crashing is not hurried.
const startAgain = 2 * time.Second

var (
	// ErrNoDaemon means no daemon runs for the TOGO_HOME, no service owns
	// one, and one started here ended before it took the lock: waiting
	// longer brings none.
	ErrNoDaemon = errors.New("no daemon can run")
	// ErrNotBack means a daemon was there, or is due, and did not answer
	// within the wait.
	ErrNotBack = errors.New("the Togo daemon is restarting or not answering; try again, or run: togo doctor")
)

// Started is what a request to start a daemon led to.
type Started struct {
	// Service is set when the service manager took the request. It owns the
	// daemon and brings it back.
	Service bool
	// PID is the process of a daemon started directly, 0 when not known.
	PID int
	// Exited receives the result of a daemon started directly once it has
	// ended. Nil when that is not known.
	Exited <-chan error
}

// Await connects to the daemon for home and returns its version. While a
// daemon holds the lock (it is starting, or on its way out with its socket
// closed) Await waits for it; once none does it calls start, again and more
// slowly if that daemon goes away too. It returns ErrNoDaemon as soon as it
// is certain that none will come, and ErrNotBack after wait.
func Await(ctx context.Context, home string, start func(context.Context) (Started, error), wait time.Duration) (net.Conn, string, error) {
	bounded, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	var (
		// known: a daemon ran here during the wait, or a service owns one.
		// One started here counts once it has listened: a daemon that takes
		// the lock and ends before that can not run on this machine.
		known   bool
		own     Started
		pending bool // own is a process that has not ended
		pause   = startAgain
		next    time.Time
		last    error
	)
	for {
		c, err := sockd.Dial(bounded, SocketPath(home))
		if err == nil {
			var version string
			if c, version, err = checked(bounded, SocketPath(home), c); err == nil {
				return c, version, nil
			}
			known = true
		}
		last = err
		if pending {
			select {
			case err := <-own.Exited:
				pending = false
				// Status 0 is a daemon that found another one running.
				if err == nil || lockHeld(home) {
					known = true
				}
				if !known {
					return nil, "", fmt.Errorf("%w: %v", ErrNoDaemon, err)
				}
			default:
			}
		}
		if pid := holder(home); pid != 0 {
			known = known || !pending || pid != own.PID
		} else if !pending && !errors.Is(last, ErrUnresponsive) && !time.Now().Before(next) && bounded.Err() == nil {
			s, err := start(bounded)
			switch {
			case err == nil:
				known = known || s.Service
				own, pending = s, !s.Service
			case bounded.Err() != nil:
				// Cut short: it says nothing about what can run here.
				known = true
			case !known && !lockHeld(home):
				return nil, "", fmt.Errorf("%w: %v", ErrNoDaemon, err)
			default:
				known = true
			}
			next = time.Now().Add(pause)
			pause *= 2
		}
		select {
		case <-ctx.Done():
			return nil, "", ctx.Err()
		case <-bounded.Done():
			if ctx.Err() != nil {
				return nil, "", ctx.Err()
			}
			return nil, "", fmt.Errorf("%w (waited %v: %v)", ErrNotBack, wait, last)
		case <-time.After(25 * time.Millisecond):
		}
	}
}

// holder returns the pid of the daemon that holds the lock, or 0: the
// process named in the pid file, when it runs and the lock is held. The pid
// file is read first because testing a free lock takes it for a moment, and
// a daemon starting in that moment would take this process for another
// daemon and end.
func holder(home string) int {
	raw, err := os.ReadFile(PIDPath(home))
	if err != nil {
		return 0
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil || pid <= 0 {
		return 0
	}
	if err := syscall.Kill(pid, 0); err != nil && !errors.Is(err, syscall.EPERM) {
		return 0
	}
	if !lockHeld(home) {
		return 0
	}
	return pid
}

// lockHeld reports whether a daemon holds the lock for home.
func lockHeld(home string) bool {
	release, err := sockd.Lock(LockPath(home))
	if err == nil {
		release()
		return false
	}
	return errors.Is(err, sockd.ErrLocked)
}
