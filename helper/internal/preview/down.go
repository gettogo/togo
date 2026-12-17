package preview

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/gettogo/togo/helper/internal/daemon"
)

// Down stops exactly what a sandbox's marker names and nothing else,
// from a fresh reading of the sandbox itself: the daemon the sandbox's
// pidfile currently names (verified three ways before any signal), the
// processes that descend from that daemon or the sandbox's tmux panes,
// the tmux server under the marker's label, and - only after proving it
// is a real folder under the system's /tmp carrying this user's own preview
// marker - the sandbox folder. It works after the launcher was killed
// as well as after a clean SIGTERM because everything is rebuilt from
// the marker and the sandbox.
func Down(ctx context.Context, root string) error {
	m, err := readMarker(root)
	if err != nil {
		return err
	}
	if err := guardSandbox(m.Root); err != nil {
		return err
	}
	if err := stopDaemon(ctx, m); err != nil {
		return err
	}
	stopStrays(m)
	killTmux(m)
	if err := os.RemoveAll(m.Root); err != nil {
		return err
	}
	return nil
}

// guardSandbox refuses to touch any path that is not a real folder
// (not a link) directly under the real /tmp with the preview prefix,
// owned by this user. No marker or pid discovery is allowed to drag a
// RemoveAll outside that boundary.
func guardSandbox(path string) error {
	clean := filepath.Clean(path)
	if filepath.Dir(clean) != tmpRoot() || !strings.HasPrefix(filepath.Base(clean), sandboxPrefix) {
		return fmt.Errorf("%s: not a preview sandbox folder under %s", path, tmpRoot())
	}
	info, err := os.Lstat(clean)
	if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return fmt.Errorf("%s: not a plain sandbox folder", path)
	}
	if info.Sys().(*syscall.Stat_t).Uid != uint32(os.Getuid()) {
		return fmt.Errorf("%s: not owned by this user", path)
	}
	return nil
}

// tmpRoot is /tmp by its real name: a link to /private/tmp on the Mac, a
// folder of its own on Linux.
func tmpRoot() string {
	if real, err := filepath.EvalSymlinks("/tmp"); err == nil {
		return real
	}
	return "/tmp"
}

// killEnv builds an environment for tmux calls that pins tmux to the
// sandbox's own socket folder and strips an inherited TMUX, so a stop
// talks to the preview's server and never to the caller's session.
func killEnv(root string) []string {
	env := make([]string, 0, 32)
	for _, kv := range os.Environ() {
		if kv == "TMUX" || strings.HasPrefix(kv, "TMUX=") ||
			strings.HasPrefix(kv, "TMUX_TMPDIR=") || strings.HasPrefix(kv, "TMUX_PANE=") {
			continue
		}
		env = append(env, kv)
	}
	return append(env, "TMUX_TMPDIR="+root)
}

// killTmux stops the sandbox's tmux server and nothing else: label and
// TMUX_TMPDIR both come from the sandbox.
func killTmux(m *markerFile) {
	cmd := exec.Command("tmux", "-L", m.Label, "kill-server")
	cmd.Env = killEnv(m.Root)
	_ = cmd.Run()
}

// currentDaemonPid reads the pid the sandbox's daemon wrote last. When
// a daemon was restarted under the same sandbox, the pidfile names the
// live one and the marker's older recording does not matter.
func currentDaemonPid(m *markerFile) int {
	raw, err := os.ReadFile(daemon.PIDPath(m.TogoHome))
	if err != nil {
		return 0
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil {
		return 0
	}
	return pid
}

// daemonAt verifies a pid IS this sandbox's daemon, not merely alive:
// the pidfile inside a folder only this preview writes must still name
// exactly it; its command line must carry `daemon`; and it must have
// started no earlier than a minute before the marker was written - the
// daemon of a sandbox cannot predate the launcher that built it, so a
// recycled pid that has been running longer is refused.
func daemonAt(m *markerFile, pid int) bool {
	if pid <= 0 || pid != currentDaemonPid(m) {
		return false
	}
	if syscall.Kill(pid, 0) != nil {
		return false
	}
	started, cmdLine, ok := psIdentity(pid)
	if !ok || !strings.Contains(cmdLine, "daemon") {
		return false
	}
	return !started.Before(m.Started.Add(-time.Minute))
}

// stopDaemon shuts the sandbox's daemon down politely - its process
// group gets a SIGTERM, then the store-lock release is awaited - and
// escalates to a verified group SIGKILL only when that stalls. A daemon
// that is already gone (lock free) is never signalled.
func stopDaemon(ctx context.Context, m *markerFile) error {
	pid := currentDaemonPid(m)
	if !holdsLock(m.TogoHome) {
		return nil
	}
	if daemonAt(m, pid) {
		_ = syscall.Kill(-pid, syscall.SIGTERM)
	}
	deadline := time.Now().Add(20 * time.Second)
	for {
		if !holdsLock(m.TogoHome) {
			return nil
		}
		if time.Now().After(deadline) {
			if daemonAt(m, pid) {
				_ = syscall.Kill(-pid, syscall.SIGKILL)
			}
			if !waitLockFree(m.TogoHome, 10*time.Second) {
				return fmt.Errorf("daemon at pid %d still holds %s", pid, daemon.LockPath(m.TogoHome))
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

// holdsLock reports whether some live process still holds the daemon's
// store lock: acquiring it non-blockingly is the proof, because the
// daemon deletes its pidfile before it finishes flushing.
func holdsLock(home string) bool {
	f, err := os.OpenFile(daemon.LockPath(home), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return false
	}
	defer f.Close()
	if err := unixFlockNB(f.Fd()); err != nil {
		return true
	}
	_ = unixFlockUnlock(f.Fd())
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

// procRow is one process snapshot: its pid, parent, and start time.
type procRow struct {
	pid, ppid int
	started   time.Time
}

// procTable reads the whole process table once: pid, ppid and start
// time for every live process.
func procTable() (map[int]procRow, error) {
	cmd := exec.Command("ps", "-axo", "pid=,ppid=,lstart=,command=")
	cmd.Env = append(os.Environ(), "LC_ALL=C")
	out, err := cmd.Output()
	if err != nil {
		return nil, err
	}
	rows := make(map[int]procRow, 512)
	sc := bufio.NewScanner(bytes.NewReader(out))
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) < 7 {
			continue
		}
		pid, err1 := strconv.Atoi(fields[0])
		ppid, err2 := strconv.Atoi(fields[1])
		if err1 != nil || err2 != nil {
			continue
		}
		started, err := time.ParseInLocation("Mon Jan 2 15:04:05 2006",
			strings.Join(fields[2:7], " "), time.Local)
		if err != nil {
			continue
		}
		rows[pid] = procRow{pid: pid, ppid: ppid, started: started}
	}
	return rows, nil
}

// psIdentity returns one process's start time and full command line.
func psIdentity(pid int) (time.Time, string, bool) {
	table, err := procTable()
	if err != nil {
		return time.Time{}, "", false
	}
	row, ok := table[pid]
	if !ok {
		return time.Time{}, "", false
	}
	cmd := exec.Command("ps", "-p", strconv.Itoa(pid), "-o", "command=")
	cmd.Env = append(os.Environ(), "LC_ALL=C")
	out, err := cmd.Output()
	return row.started, strings.TrimSpace(string(out)), err == nil
}

// sandboxDescendants collects every process that descends from the
// sandbox's own roots: the daemon's process tree, the tmux server's,
// and each pane's. It never matches on command-line text, so a
// bystander - an editor, a grep, a shell - that merely mentions the
// sandbox path is not part of it.
func sandboxDescendants(m *markerFile) []procRow {
	roots := []int{}
	if pid := currentDaemonPid(m); pid > 0 && daemonAt(m, pid) {
		roots = append(roots, pid)
	}
	if server, ok := tmuxPids(m); ok {
		roots = append(roots, server...)
	}
	table, err := procTable()
	if err != nil {
		return nil
	}
	children := map[int][]int{}
	for _, row := range table {
		children[row.ppid] = append(children[row.ppid], row.pid)
	}
	var out []procRow
	seen := map[int]bool{os.Getpid(): true}
	var walk func(int)
	walk = func(pid int) {
		if seen[pid] {
			return
		}
		seen[pid] = true
		row, ok := table[pid]
		if !ok {
			return
		}
		out = append(out, row)
		for _, child := range children[pid] {
			walk(child)
		}
	}
	for _, root := range roots {
		for _, child := range children[root] {
			walk(child)
		}
	}
	return out
}

// tmuxPids returns the tmux server's pid and every pane pid under the
// sandbox's label, or false when the server is not answering. Both
// calls run pinned to the sandbox's tmux socket folder.
func tmuxPids(m *markerFile) ([]int, bool) {
	panes := exec.Command("tmux", "-L", m.Label, "list-panes", "-a", "-F", "#{pane_pid}")
	panes.Env = killEnv(m.Root)
	out, err := panes.Output()
	if err != nil {
		return nil, false
	}
	var pids []int
	for _, line := range strings.Split(string(out), "\n") {
		if pid, err := strconv.Atoi(strings.TrimSpace(line)); err == nil {
			pids = append(pids, pid)
		}
	}
	server := exec.Command("tmux", "-L", m.Label, "display-message", "-p", "#{pid}")
	server.Env = killEnv(m.Root)
	out, err = server.Output()
	if err != nil {
		return nil, false
	}
	if pid, err := strconv.Atoi(strings.TrimSpace(string(out))); err == nil {
		pids = append(pids, pid)
		return pids, true
	}
	return nil, false
}

// stopStrays kills exactly the sandbox's own descendants. Each pid's
// identity - alive, and the same start time as when collected - is
// re-checked immediately before its signal, so a pid recycled between
// the scan and the kill survives.
func stopStrays(m *markerFile) {
	victims := sandboxDescendants(m)
	var asked []procRow
	for _, row := range victims {
		if signalIfSame(row, syscall.SIGTERM) {
			asked = append(asked, row)
		}
	}
	if len(asked) == 0 {
		return
	}
	time.Sleep(2 * time.Second)
	for _, row := range asked {
		signalIfSame(row, syscall.SIGKILL)
	}
}

// signalIfSame signals a process only if it is still alive with exactly
// the start time it was collected with: in the two seconds before the
// last signal, its pid may have gone to a stranger.
func signalIfSame(row procRow, sig syscall.Signal) bool {
	table, err := procTable()
	if err != nil {
		return false
	}
	now, ok := table[row.pid]
	if !ok || !now.started.Equal(row.started) {
		return false
	}
	return syscall.Kill(row.pid, sig) == nil
}
