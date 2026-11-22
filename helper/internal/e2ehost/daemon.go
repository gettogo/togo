package e2ehost

import (
	"errors"
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/gettogo/togo/helper/internal/daemon"
	"github.com/gettogo/togo/helper/internal/sockd"
)

// daemonRunning reports whether a daemon holds the lock for togoHome.
func daemonRunning(togoHome string) bool {
	release, err := sockd.Lock(daemon.LockPath(togoHome))
	if err == nil {
		release()
		return false
	}
	return errors.Is(err, sockd.ErrLocked)
}

// stopDaemon ends the daemon of the staged home, if one runs: SIGTERM, then
// SIGKILL after five seconds, to its process group when it leads one. The pid
// is trusted only while the daemon holds its lock, so a stale file cannot
// point at an unrelated process.
func stopDaemon(togoHome string) {
	if !daemonRunning(togoHome) {
		return
	}
	raw, err := os.ReadFile(daemon.PIDPath(togoHome))
	if err != nil {
		return
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil || pid <= 1 {
		return
	}
	for _, sig := range []syscall.Signal{syscall.SIGTERM, syscall.SIGKILL} {
		if pgid, err := syscall.Getpgid(pid); err == nil && pgid == pid {
			_ = syscall.Kill(-pid, sig)
		} else {
			_ = syscall.Kill(pid, sig)
		}
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			if !daemonRunning(togoHome) {
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
}
