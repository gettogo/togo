package preview

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Down stops exactly what a sandbox's layout names and nothing else, from
// a fresh reading of the sandbox itself, and works after the launcher was
// killed at any moment: the marker is written before anything starts.
// The folder goes last, and only when nothing of it runs any more; when
// something does, Down says what and keeps the sandbox.
func Down(ctx context.Context, root string, log func(string, ...any)) error {
	m, err := checkLayout(root)
	if err != nil {
		return err
	}
	return teardown(ctx, m, nil, log)
}

// teardown stops the daemon, the agents and the private tmux server of a
// checked sandbox, proves none of them runs any more, and removes the
// folder. made, when given, is the folder as this run made it: anything
// else under that name is left alone.
func teardown(ctx context.Context, m *markerFile, made os.FileInfo, log func(string, ...any)) error {
	before, err := os.Lstat(m.Root)
	if err != nil {
		return err
	}
	if made != nil && !os.SameFile(before, made) {
		return fmt.Errorf("%s is no longer the folder this run made; it stays", m.Root)
	}
	tmuxBin, tmuxErr := findTmux()
	if tmuxErr != nil && accepts(m.tmuxSocket()) {
		return fmt.Errorf("the private tmux server of %s still runs and %v; nothing was stopped and the sandbox stays", m.Root, tmuxErr)
	}
	if err := callOff(m); err != nil {
		return err
	}
	// The processes under the helper are collected while it still runs:
	// once it is gone they belong to no one we can prove.
	under := sandboxDescendants(m, tmuxBin)
	if rows := daemonRows(m); len(rows) > 0 || holdsLock(m) {
		logf(log, "stopping the helper (pid %v)", pidsOf(rows))
		if err := stopDaemon(ctx, m, rows); err != nil {
			return fmt.Errorf("%w; the sandbox %s stays", err, m.Root)
		}
	}
	logf(log, "stopping the agent processes")
	left := stopStrays(m, tmuxBin, under)
	if accepts(m.tmuxSocket()) {
		logf(log, "stopping the private tmux server %s", m.Label)
		if err := killTmux(m, tmuxBin); err != nil {
			return fmt.Errorf("%w; the sandbox %s stays", err, m.Root)
		}
	}
	if len(left) > 0 {
		return fmt.Errorf("processes %v of %s did not stop; the sandbox stays", left, m.Root)
	}
	if holdsLock(m) {
		return fmt.Errorf("something holds %s again; the sandbox %s stays", m.lockPath(), m.Root)
	}
	again, err := checkLayout(m.Root)
	if err != nil {
		return err
	}
	if now, err := os.Lstat(again.Root); err != nil || !os.SameFile(now, before) {
		return fmt.Errorf("%s changed under the teardown; it stays", m.Root)
	}
	logf(log, "removing %s", m.Root)
	// The marker goes first. A launch step that comes late finds either
	// the launch called off or no marker, and refuses; removing the folder
	// in any order could take the first away before the second.
	if err := os.Remove(m.markerPath()); err != nil {
		return err
	}
	return os.RemoveAll(m.Root)
}

// tmpRoot is /tmp by its real name: a link to /private/tmp on the Mac, a
// folder of its own on Linux.
func tmpRoot() string {
	if real, err := filepath.EvalSymlinks("/tmp"); err == nil {
		return real
	}
	return "/tmp"
}

// accepts reports whether something listens on a Unix socket.
func accepts(socket string) bool {
	c, err := net.DialTimeout("unix", socket, 2*time.Second)
	if err != nil {
		return false
	}
	c.Close()
	return true
}

// tmuxCmd runs the sandbox's tmux, pinned to its socket folder and label,
// with a bound on how long it may take.
func tmuxCmd(ctx context.Context, m *markerFile, tmuxBin string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, tmuxBin, append([]string{"-L", m.Label}, args...)...)
	cmd.Env = toolEnv(m)
	return cmd
}

// killTmux stops the sandbox's tmux server and proves it is gone: the
// label and the socket folder both come from the sandbox.
func killTmux(m *markerFile, tmuxBin string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	out, runErr := tmuxCmd(ctx, m, tmuxBin, "kill-server").CombinedOutput()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(200 * time.Millisecond) {
		if !accepts(m.tmuxSocket()) {
			return nil
		}
	}
	if runErr != nil {
		return fmt.Errorf("the private tmux server %s still runs: tmux kill-server: %v %s", m.tmuxSocket(), runErr, strings.TrimSpace(string(out)))
	}
	return fmt.Errorf("the private tmux server %s still runs after kill-server", m.tmuxSocket())
}

// stopDaemon shuts the sandbox's helper down politely - each verified
// helper process gets a SIGTERM, its group too when it leads it - and
// escalates to SIGKILL when that stalls. It is done when no verified
// helper process runs and nothing holds the lock. Waits are bounded; a
// helper that will not let go is an error.
func stopDaemon(ctx context.Context, m *markerFile, rows []procRow) error {
	for _, row := range rows {
		signalTree(row, syscall.SIGTERM)
	}
	deadline := time.Now().Add(20 * time.Second)
	for holdsLock(m) || anyAlive(rows) {
		if time.Now().After(deadline) {
			for _, row := range rows {
				signalTree(row, syscall.SIGKILL)
			}
			for end := time.Now().Add(10 * time.Second); holdsLock(m) || anyAlive(rows); time.Sleep(200 * time.Millisecond) {
				if time.Now().After(end) {
					return fmt.Errorf("the helper (pid %v) still runs or holds %s", pidsOf(rows), m.lockPath())
				}
			}
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("stopping the helper: %w", ctx.Err())
		case <-time.After(200 * time.Millisecond):
		}
		// A helper still starting writes its pidfile late: signal it
		// once it is provably the helper.
		for _, row := range daemonRows(m) {
			if !containsRow(rows, row) {
				rows = append(rows, row)
				signalTree(row, syscall.SIGTERM)
			}
		}
	}
	return nil
}

func containsRow(rows []procRow, row procRow) bool {
	for _, r := range rows {
		if r.pid == row.pid && r.started.Equal(row.started) {
			return true
		}
	}
	return false
}

// sweepDead reaps previews nobody owns any more: a folder is touched only
// when its whole layout checks out as this user's own preview and its
// launcher is gone, nothing holds its helper's lock and no helper of it
// is starting. Anything else - someone's tgp-* folder, a link, a marker
// naming other paths - is only named, never touched.
func sweepDead(log func(string, ...any)) {
	dirs, _ := filepath.Glob(filepath.Join(tmpRoot(), sandboxPrefix+"*"))
	for _, dir := range dirs {
		m, err := checkLayout(dir)
		if err != nil {
			logf(log, "leaving %s alone: %v", dir, err)
			continue
		}
		if launcherLives(m) || holdsLock(m) || len(daemonRows(m)) > 0 {
			continue
		}
		logf(log, "clearing the dead preview %s", m.Root)
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		if err := teardown(ctx, m, nil, log); err != nil {
			logf(log, "clearing %s: %v", m.Root, err)
		}
		cancel()
	}
}

// launcherLives reports whether the preview's own launcher is still
// running. A bare pid check is not enough - pids are recycled - so the
// process must also have started within a minute after and ten minutes
// before the marker's start, which a recycled long-lived process never
// satisfies.
func launcherLives(m *markerFile) bool {
	if m.Launcher <= 1 {
		return false
	}
	if err := syscall.Kill(m.Launcher, 0); err != nil && !errors.Is(err, syscall.EPERM) {
		return false
	}
	started, _, ok := psIdentity(m.Launcher)
	if !ok {
		return false
	}
	return !started.After(m.Started.Add(time.Minute)) &&
		!started.Before(m.Started.Add(-10*time.Minute))
}

// sandboxDescendants collects every process that descends from the
// sandbox's own roots: the daemon's process tree, the tmux server's,
// and each pane's. It never matches on command-line text, so a
// bystander - an editor, a grep, a shell - that merely mentions the
// sandbox path is not part of it.
func sandboxDescendants(m *markerFile, tmuxBin string) []procRow {
	roots := pidsOf(daemonRows(m))
	if tmuxBin != "" && accepts(m.tmuxSocket()) {
		roots = append(roots, tmuxPids(m, tmuxBin)...)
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
	seen := map[int]bool{os.Getpid(): true, 1: true}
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
// sandbox's label.
func tmuxPids(m *markerFile, tmuxBin string) []int {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var pids []int
	if out, err := tmuxCmd(ctx, m, tmuxBin, "list-panes", "-a", "-F", "#{pane_pid}").Output(); err == nil {
		for _, line := range strings.Split(string(out), "\n") {
			if pid, err := strconv.Atoi(strings.TrimSpace(line)); err == nil && pid > 1 {
				pids = append(pids, pid)
			}
		}
	}
	if out, err := tmuxCmd(ctx, m, tmuxBin, "display-message", "-p", "#{pid}").Output(); err == nil {
		if pid, err := strconv.Atoi(strings.TrimSpace(string(out))); err == nil && pid > 1 {
			pids = append(pids, pid)
		}
	}
	return pids
}

// stopStrays kills exactly the sandbox's own descendants - those found
// before the helper stopped and those found now - and returns the
// pids still alive afterwards. Each pid's identity - alive, and the same
// start time as when collected - is re-checked before its signal, so a
// pid recycled between the scan and the kill survives.
func stopStrays(m *markerFile, tmuxBin string, before []procRow) []int {
	var asked []procRow
	for _, row := range append(before, sandboxDescendants(m, tmuxBin)...) {
		if containsRow(asked, row) {
			continue
		}
		if signalIfSame(row, syscall.SIGTERM) {
			asked = append(asked, row)
		}
	}
	if len(asked) == 0 {
		return nil
	}
	time.Sleep(2 * time.Second)
	for _, row := range asked {
		signalIfSame(row, syscall.SIGKILL)
	}
	var left []int
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(200 * time.Millisecond) {
		left = left[:0]
		for _, row := range asked {
			if signalIfSame(row, 0) {
				left = append(left, row.pid)
			}
		}
		if len(left) == 0 || time.Now().After(deadline) {
			return left
		}
	}
}
