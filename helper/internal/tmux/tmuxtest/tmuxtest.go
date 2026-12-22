// Package tmuxtest provides helpers for tests that drive a real tmux server
// on a private socket, keeping the production code free of testing imports.
package tmuxtest

import (
	"cmp"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness/procs"
	"github.com/gettogo/togo/helper/internal/tmux"
)

var (
	counter   uint64
	sweepOnce sync.Once
)

// New returns a Client bound to a unique private socket label and registers
// cleanup that stops the server on that label, waits until every process it
// started is gone (a pane's shell or agent, or the program its output is
// piped to, may still be writing into the test's folders just after
// kill-server returns), and deletes its socket file. The first call in a process also stops the servers that earlier,
// killed test runs left behind (SweepStale). The test is skipped when tmux
// is not on PATH. The returned client never uses the default socket.
func New(t testing.TB) *tmux.Client {
	t.Helper()
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux not on PATH")
	}
	sweepOnce.Do(func() { SweepStale(tmuxBin()) })
	label := fmt.Sprintf("togo-test-%d-%d", os.Getpid(), atomic.AddUint64(&counter, 1))
	c := tmux.NewLabel(label)
	t.Cleanup(func() { stop(c.Bin, label) })
	return c
}

// tmuxBin is the tmux program the sweep uses.
func tmuxBin() string {
	p, _ := exec.LookPath("tmux")
	return p
}

// stop ends the server on label and everything it started.
func stop(bin, label string) {
	pids := serverTree(bin, label)
	err := exec.Command(bin, "-L", label, "kill-server").Run()
	Reap(pids, 5*time.Second)
	// tmux 3.6 leaves the socket file behind after kill-server. A failed
	// kill must not strand a running server by unlinking its only socket.
	path := SocketPath(label)
	if err != nil && !StaleSocket(path) {
		return
	}
	_ = os.Remove(path)
}

// StaleSocket reports only definite absence or a socket with no listener.
func StaleSocket(path string) bool {
	c, err := net.DialTimeout("unix", path, 250*time.Millisecond)
	if c != nil {
		c.Close()
	}
	return errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ECONNREFUSED)
}

// serverTree lists the server on label, its panes' processes and
// everything they started. A pipe-pane program is the server's own child,
// not a pane's.
func serverTree(bin, label string) []procs.Identity {
	out, err := exec.Command(bin, "-L", label, "list-panes", "-a", "-F", "#{pid} #{pane_pid}").Output()
	if err != nil {
		return nil
	}
	var roots []int
	for _, f := range strings.Fields(string(out)) {
		if n, err := strconv.Atoi(f); err == nil && n > 1 {
			roots = append(roots, n)
		}
	}
	return Tree(roots...)
}

// Tree lists the processes in roots and all their descendants, each with
// its birth, so that a pid taken over later is not mistaken for it.
func Tree(roots ...int) []procs.Identity {
	if len(roots) == 0 {
		return nil
	}
	before := parents()
	kids := map[int][]int{}
	for pid, ppid := range before {
		kids[ppid] = append(kids[ppid], pid)
	}
	all := append([]int(nil), roots...)
	for i := 0; i < len(all); i++ {
		all = append(all, kids[all[i]]...)
	}
	var out []procs.Identity
	for _, pid := range all {
		if p, err := procs.Identify(pid); err == nil {
			out = append(out, p)
		}
	}
	// A pid that changed hands before its birth was read has another
	// parent now: it is left out.
	after := parents()
	return slices.DeleteFunc(out, func(p procs.Identity) bool {
		ppid, ok := after[p.PID]
		return !ok || ppid != before[p.PID]
	})
}

// parents maps every process to its parent.
func parents() map[int]int {
	out, _ := exec.Command("ps", "-axo", "pid=,ppid=").Output()
	of := map[int]int{}
	for _, line := range strings.Split(string(out), "\n") {
		f := strings.Fields(line)
		if len(f) != 2 {
			continue
		}
		pid, e1 := strconv.Atoi(f[0])
		ppid, e2 := strconv.Atoi(f[1])
		if e1 == nil && e2 == nil {
			of[pid] = ppid
		}
	}
	return of
}

func alive(pid int) bool {
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

// Reap waits for the processes to end, killing the ones that outlast a
// fifth of the limit.
func Reap(ps []procs.Identity, limit time.Duration) {
	start := time.Now()
	killed := false
	for {
		left := 0
		for _, p := range ps {
			if p.Alive() {
				left++
				if !killed && time.Since(start) > limit/5 {
					p.Signal(syscall.SIGKILL, false)
				}
			}
		}
		if left == 0 || time.Since(start) > limit {
			return
		}
		if time.Since(start) > limit/5 {
			killed = true
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// SweepStale stops the tmux servers on togo-test sockets whose test process
// is gone: a run that was killed or timed out never ran its cleanup. A
// server whose process is alive belongs to a test running now and is left
// alone. TOGO_TEST_NO_SWEEP=1 turns it off.
func SweepStale(bin string) {
	if bin == "" || os.Getenv("TOGO_TEST_NO_SWEEP") != "" {
		return
	}
	socks, _ := filepath.Glob(filepath.Join(filepath.Dir(SocketPath("x")), "togo-test-*"))
	for _, s := range socks {
		parts := strings.Split(strings.TrimPrefix(filepath.Base(s), "togo-test-"), "-")
		pid, err := strconv.Atoi(parts[0])
		if err != nil || alive(pid) {
			continue
		}
		stop(bin, filepath.Base(s))
	}
}

// SocketPath returns where tmux puts the socket for label:
// $TMUX_TMPDIR (default /tmp), then tmux-UID, then the label.
func SocketPath(label string) string {
	dir := cmp.Or(os.Getenv("TMUX_TMPDIR"), "/tmp")
	return filepath.Join(dir, fmt.Sprintf("tmux-%d", os.Getuid()), label)
}
