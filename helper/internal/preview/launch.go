package preview

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// The helper is started through a launch step of togo-preview itself:
// the step checks the sandbox, writes the launch file with its own pid
// and start time (O_EXCL, no link), refuses if the launch was called off
// or the sandbox is gone, and only then execs togo daemon - the same
// process, so the launch file names the helper from before it takes its
// lock. A teardown calls the launch off first: a step not yet there
// refuses, and one already there is named in the launch file. Each side
// writes its own file before it reads the other's, so one of them always
// sees the other.

// launchRecord is who the sandbox's helper is: its pid and its start
// time in whole seconds of UTC, as ps reports it.
type launchRecord struct {
	PID     int
	Started int64
}

func (m *markerFile) launchPath() string { return filepath.Join(m.Root, "launch.json") }
func (m *markerFile) offPath() string    { return filepath.Join(m.Root, "launch.off") }

// errCalledOff is the launch step's answer when a teardown came first.
var errCalledOff = errors.New("the launch was called off: the preview is being taken down")

// Launch is the hidden launch step: it records this process as the
// sandbox's helper and becomes togoBin daemon. It returns only on a
// refusal or a failed exec.
func Launch(root, togoBin string) error {
	m, err := checkLayout(root)
	if err != nil {
		return err
	}
	if called(m.offPath()) {
		return errCalledOff
	}
	table, err := procTable()
	if err != nil {
		return err
	}
	self, ok := table[os.Getpid()]
	if !ok {
		return fmt.Errorf("launch: cannot read this process's start time")
	}
	raw, err := json.Marshal(launchRecord{PID: self.pid, Started: self.started.Unix()})
	if err != nil {
		return err
	}
	f, err := os.OpenFile(m.launchPath(), os.O_CREATE|os.O_EXCL|os.O_WRONLY|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return fmt.Errorf("launch: %w", err)
	}
	if _, err := f.Write(raw); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if called(m.offPath()) {
		return errCalledOff
	}
	if _, err := checkLayout(root); err != nil {
		return err
	}
	return syscall.Exec(togoBin, []string{togoBin, "daemon"}, os.Environ())
}

// called reports whether a file exists at path, without following a link.
func called(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

// callOff tells a launch step that has not written its launch file yet
// to refuse.
func callOff(m *markerFile) error {
	f, err := os.OpenFile(m.offPath(), os.O_CREATE|os.O_WRONLY|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return fmt.Errorf("calling the launch off: %w", err)
	}
	return f.Close()
}

// readLaunch reads the launch file; the caller has checked the layout.
func readLaunch(m *markerFile) (launchRecord, bool) {
	raw, err := readOwnFile(m.launchPath())
	if err != nil {
		return launchRecord{}, false
	}
	var rec launchRecord
	if json.Unmarshal(raw, &rec) != nil || rec.PID <= 1 {
		return launchRecord{}, false
	}
	return rec, true
}

// daemonRows is every live process that is provably the sandbox's
// helper: the one the launch file names, alive with that very start
// time; and, only while some process holds the helper's lock, the one
// the pidfile names, if it runs a daemon and started after the sandbox
// was made (a helper started again by hand with the contract's
// environment). With the lock free the pidfile is not evidence of
// anything and is not read.
func daemonRows(m *markerFile) []procRow {
	table, err := procTable()
	if err != nil {
		return nil
	}
	var out []procRow
	if rec, ok := readLaunch(m); ok {
		if row, ok := table[rec.PID]; ok && row.started.Unix() == rec.Started {
			out = append(out, row)
		}
	}
	if !holdsLock(m) {
		return out
	}
	pid := currentDaemonPid(m)
	row, ok := table[pid]
	if !ok || len(out) > 0 && out[0].pid == pid ||
		row.started.Before(m.Started.Add(-time.Minute).Truncate(time.Second)) {
		return out
	}
	if _, cmdLine, ok := psIdentity(pid); ok && strings.Contains(cmdLine, "daemon") {
		out = append(out, row)
	}
	return out
}

// signalTree signals a verified process, and its process group only when
// it leads that group: a helper started by hand sits in a group it does
// not lead, and that group is someone else's.
func signalTree(row procRow, sig syscall.Signal) bool {
	if !signalIfSame(row, sig) {
		return false
	}
	if pgid, err := syscall.Getpgid(row.pid); err == nil && pgid == row.pid {
		_ = syscall.Kill(-row.pid, sig)
	}
	return true
}

// anyAlive reports whether any of rows still runs with its start time.
func anyAlive(rows []procRow) bool {
	for _, row := range rows {
		if signalIfSame(row, 0) {
			return true
		}
	}
	return false
}

// pidsOf lists the pids of rows.
func pidsOf(rows []procRow) []int {
	out := make([]int, len(rows))
	for i, row := range rows {
		out[i] = row.pid
	}
	return out
}
