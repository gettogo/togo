package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/gettogo/togo/helper/internal/rpc"
	"github.com/gettogo/togo/helper/internal/sockd"
	"github.com/gettogo/togo/helper/internal/wire"
)

// ServeWait bounds how long serve waits for a daemon that is restarting.
// It covers a daemon's way out after its socket closes (2 s for the
// workspace streams, then the exit steps' 9 s, exit.go) and leaves 4 s for
// the next one to start.
const ServeWait = 15 * time.Second

// unsharedWait bounds the wait of a serve that cannot share it. With the
// 2 s a hello may take it stays under the 10 s the app gives a connection.
const unsharedWait = 6 * time.Second

// outageAge is when a wait no daemon ended is over: the next serve begins
// a new one. It is far above ServeWait, so a daemon that never comes back
// costs a client one connection in a while, not every one.
const outageAge = 10 * time.Minute

// startAgain is the pause before a second request to start a daemon; it
// doubles with each one, so a daemon that keeps crashing is not hurried.
const startAgain = 2 * time.Second

var (
	// ErrNoDaemon means no daemon runs for the TOGO_HOME, no service owns
	// one, and one started here ended before it took the lock: waiting
	// longer brings none.
	ErrNoDaemon = errors.New("no daemon can run")
	// ErrNotBack means a daemon was there, or is due, and did not come up
	// within the wait.
	ErrNotBack = errors.New("the Togo helper did not come back; chat is unavailable for this connection")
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
// daemon holds the lock (it is starting, being built, or on its way out with
// its socket closed) Await waits for it; once none does it calls start,
// again and more slowly if that daemon goes away too. It returns ErrNoDaemon
// as soon as it is certain that none will come, ErrUnresponsive as soon as
// one is there and does not answer hello in time or refuses it, and
// ErrNotBack after wait.
//
// The wait is shared (waitLeft): a client that gave up on one serve and
// started another gets the rest of the first one's wait, not a new one.
func Await(ctx context.Context, home string, start func(context.Context) (Started, error), wait time.Duration) (net.Conn, string, error) {
	bounded, cancel := context.WithCancel(ctx)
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
		limit   *time.Timer
	)
	// begin takes up the shared wait. It is not touched for a daemon that
	// is simply there.
	begin := func() {
		if limit == nil {
			limit = time.AfterFunc(waitLeft(home, wait), cancel)
		}
	}
	defer func() {
		if limit != nil {
			limit.Stop()
		}
	}()
	for {
		c, err := sockd.Dial(bounded, SocketPath(home))
		if err == nil {
			var version string
			if c, version, err = checked(bounded, SocketPath(home), c); err == nil {
				if err = awaitBuilt(bounded, home, begin); err == nil {
					os.Remove(waitPath(home))
					return c, version, nil
				}
				c.Close()
			} else if !goingAway(err) {
				return nil, "", err
			}
			known = true
		}
		last = err
		begin()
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
		} else if !pending && !time.Now().Before(next) && bounded.Err() == nil {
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
			return nil, "", fmt.Errorf("%w (waited up to %v: %v)", ErrNotBack, wait, last)
		case <-time.After(25 * time.Millisecond):
		}
	}
}

// errNotBuilt means a daemon answered hello and ended, or failed, before it
// was built.
var errNotBuilt = errors.New("daemon ended before it was ready")

// builtSoon is how long a daemon that is simply there may take to show it.
const builtSoon = 250 * time.Millisecond

// awaitBuilt returns nil once the daemon for home has been built. hello
// does not tell: it is answered while Build runs, and a Build that fails
// ends the daemon. It calls slow when the answer is not there at once, and
// gives up when ctx ends.
func awaitBuilt(ctx context.Context, home string, slow func()) error {
	result := make(chan error, 1)
	go func() { result <- built(ctx, home) }()
	select {
	case err := <-result:
		return err
	case <-time.After(builtSoon):
	}
	slow()
	return <-result
}

// builtProbe asks for something no daemon does: every version refuses
// params that are not an object before it looks at anything else. The method
// is one every version runs concurrently. Only during such a call does a
// daemon notice that the client left, and let go of the call; any other
// would stay in it, with its connection, until the daemon is built.
const builtProbe = `{"jsonrpc":"2.0","id":2,"method":"` + wire.MethodFsRead + `","params":[]}`

// built makes one call on a connection of its own. The daemon holds every
// call until it is built, and answers with an internal error or hangs up
// when Build fails. Any other answer comes from a daemon that is built.
func built(ctx context.Context, home string) error {
	c, err := sockd.Dial(ctx, SocketPath(home))
	if err != nil {
		return err
	}
	defer c.Close()
	defer context.AfterFunc(ctx, func() { c.Close() })()
	const id = 2
	for _, frame := range []string{probeHello, builtProbe} {
		if err := rpc.WriteFrame(c, []byte(frame)); err != nil {
			return fmt.Errorf("%w: %w", errNotBuilt, err)
		}
	}
	for {
		payload, err := rpc.ReadFrame(c)
		if err != nil {
			return fmt.Errorf("%w: %w", errNotBuilt, err)
		}
		var reply struct {
			ID    int        `json:"id"`
			Error *rpc.Error `json:"error"`
		}
		if err := json.Unmarshal(payload, &reply); err != nil {
			return fmt.Errorf("%w: %w", errNotBuilt, err)
		}
		if reply.ID != id {
			continue
		}
		if reply.Error != nil && reply.Error.Code == rpc.CodeInternal {
			return errNotBuilt
		}
		return nil
	}
}

// goingAway reports whether a failed hello means that the connection ended
// under it, as when a daemon stops. Any other failure (no answer in time,
// a complete answer that is not a greeting) comes from a daemon that is
// there and stays so.
func goingAway(err error) bool {
	if !errors.Is(err, ErrUnresponsive) {
		return true // the second connection was not accepted
	}
	for _, end := range []error{io.EOF, io.ErrUnexpectedEOF, syscall.ECONNRESET, syscall.EPIPE} {
		if errors.Is(err, end) {
			return true
		}
	}
	return false
}

// waitPath is the file whose time says since when the daemon for home has
// been waited for. The daemon removes it once it is built, whether or not
// anyone waits then; so does a serve that finds it built, for daemons of
// versions that do not. One that only listens or answers hello has not
// shown that it is back.
func waitPath(home string) string {
	return filepath.Join(home, "run", "serve-wait")
}

// waitLeft returns what is left of wait since the first serve began to wait
// for the daemon, and at least StartWait, the time a daemon started now
// gets. Clients give up on a silent serve before the longest restart ends;
// with a wait of its own each new serve would be given up on too, and none
// would ever get to serve the terminal without a daemon. Where the wait
// cannot be shared it is therefore cut to unsharedWait.
func waitLeft(home string, wait time.Duration) time.Duration {
	path := waitPath(home)
	if os.MkdirAll(filepath.Dir(path), 0o700) != nil {
		return min(wait, unsharedWait)
	}
	for range 2 {
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err == nil {
			f.Close()
			return wait
		}
		info, err := os.Stat(path)
		if err != nil {
			continue
		}
		if waited := time.Since(info.ModTime()); waited >= 0 && waited < outageAge {
			return max(wait-waited, min(wait, StartWait))
		}
		// Left by an old outage, or from the future: the clock was set back.
		os.Remove(path)
	}
	return min(wait, unsharedWait)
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
