package preview

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/gettogo/togo/helper/internal/daemon"
	"golang.org/x/sys/unix"
)

// Down stops exactly what a sandbox's marker names and nothing else: the
// daemon it recorded (verified to still be that process), any process
// whose command line runs from inside the sandbox, the tmux server under
// the marker's own label, and the sandbox folder. It runs just as well
// after the launcher was killed as after a clean SIGTERM, because it
// reconstructs everything from the marker file.
func Down(ctx context.Context, root string) error {
	m, err := readMarker(root)
	if err != nil {
		return err
	}
	if err := stopDaemon(ctx, m); err != nil {
		return err
	}
	stopStrays(m)
	if out, err := exec.Command("tmux", "-L", m.Label, "kill-server").CombinedOutput(); err != nil {
		out, _ = exec.Command("tmux", "-L", m.Label, "kill-server").CombinedOutput()
		_ = out
	}
	if err := os.RemoveAll(root); err != nil {
		return err
	}
	logf(nil, "preview down: %s", root)
	return nil
}

// stopDaemon shuts the recorded daemon down politely - ask it to stop
// through its own socket, then wait for it to release the store lock -
// and escalates to a verified kill only when that stalls. The pid is
// used only after its command line is checked against the sandbox, so a
// recycled pid can never take down someone else's process.
func stopDaemon(ctx context.Context, m *markerFile) error {
	if m.PID > 0 && sameProcess(m) {
		_ = syscall.Kill(-m.PID, syscall.SIGTERM)
	}
	deadline := time.Now().Add(20 * time.Second)
	for {
		if !holdsLock(m.TogoHome) {
			return nil
		}
		if time.Now().After(deadline) {
			if sameProcess(m) {
				_ = syscall.Kill(-m.PID, syscall.SIGKILL)
			}
			if !waitLockFree(m.TogoHome, 10*time.Second) {
				return fmt.Errorf("daemon at pid %d still holds %s", m.PID, daemon.LockPath(m.TogoHome))
			}
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
	}
}

// sameProcess reports whether the marker's pid is still the sandbox's
// own daemon: the pidfile inside the sandbox's TOGO_HOME - a folder the
// sandbox owns - must still name that pid, and the process must be
// alive. A recycled pid fails the pidfile half, so a kill can never hit
// someone else's process.
func sameProcess(m *markerFile) bool {
	raw, err := os.ReadFile(daemon.PIDPath(m.TogoHome))
	if err != nil || strings.TrimSpace(string(raw)) != strconv.Itoa(m.PID) {
		return false
	}
	return syscall.Kill(m.PID, 0) == nil
}

// holdsLock reports whether some live process still holds the daemon's
// store lock: acquiring it non-blockingly is the proof, because the
// daemon deletes its pidfile before it finishes flushing.
func holdsLock(home string) bool {
	f, err := os.OpenFile(daemon.LockPath(home), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return false
	}
	defer f.Close()
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return true
	}
	_ = unix.Flock(int(f.Fd()), unix.LOCK_UN)
	return false
}

func waitLockFree(home string, wait time.Duration) bool {
	deadline := time.Now().Add(wait)
	for time.Now().Before(deadline) {
		if !holdsLock(home) {
			return true
		}
		time.Sleep(200 * time.Millisecond)
	}
	return !holdsLock(home)
}

// stopStrays kills anything still running out of the sandbox folder -
// stand-in panes that outlived their tmux server, an agent server left
// behind - by command-line prefix, so the sandbox leaves no processes.
func stopStrays(m *markerFile) {
	out, err := exec.Command("ps", "-axo", "pid=,command=").Output()
	if err != nil {
		return
	}
	sc := bufio.NewScanner(bytes.NewReader(out))
	var killed []int
	for sc.Scan() {
		line := sc.Text()
		pidText, cmdLine, ok := strings.Cut(strings.TrimSpace(line), " ")
		if !ok || !strings.Contains(cmdLine, m.Root) {
			continue
		}
		pid, err := strconv.Atoi(pidText)
		if err != nil || pid == os.Getpid() || pid == m.PID {
			continue
		}
		if syscall.Kill(pid, syscall.SIGTERM) == nil {
			killed = append(killed, pid)
		}
	}
	time.Sleep(2 * time.Second)
	for _, pid := range killed {
		if syscall.Kill(pid, 0) == nil {
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
	}
}
