package preview

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"

	"golang.org/x/sys/unix"
)

// The helper is started through a launch step of togo-preview itself:
// the step checks the sandbox and that its marker names the step's own
// run, writes the launch file with its run, pid and start time
// (O_EXCL, no link), refuses if the launch was called off or the
// sandbox is gone, and only then execs togo daemon - the same process,
// so the launch file names the helper from before it takes its lock. A
// teardown calls the launch off first: a step not yet there refuses, and
// one already there is named in the launch file. Each side writes its
// own file before it reads the other's, so one of them always sees the
// other. The launch file is the only thing that names the helper: the
// helper's own pidfile proves nothing, because a helper started again
// by hand takes the lock before it replaces a stale one.

// launchRecord is who the sandbox's helper is: the run that launched it,
// its pid and its start time in whole seconds of UTC, as ps reports it.
type launchRecord struct {
	Run     string
	PID     int
	Started int64
}

func (m *markerFile) launchPath() string { return filepath.Join(m.Root, "launch.json") }
func (m *markerFile) offPath() string    { return filepath.Join(m.Root, "launch.off") }

// newRun is a run's identity: random, so a later up under the same path
// is never taken for this one.
func newRun() (string, error) {
	b := make([]byte, 12)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// errCalledOff is the launch step's answer when a teardown came first.
var errCalledOff = errors.New("the launch was called off: the preview is being taken down")

// Launch is the hidden launch step of run: it records this process as
// the sandbox's helper and becomes togoBin daemon. It returns only on a
// refusal or a failed exec.
func Launch(root, run, togoBin string) error {
	m, err := checkLayout(root)
	if err != nil {
		return err
	}
	if m.Run != run {
		return fmt.Errorf("launch: %s holds another preview run", m.Root)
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
	raw, err := json.Marshal(launchRecord{Run: run, PID: self.pid, Started: self.started.Unix()})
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
	if again, err := checkLayout(root); err != nil || again.Run != run {
		return fmt.Errorf("launch: %s is gone or holds another run", m.Root)
	}
	return syscall.Exec(togoBin, []string{togoBin, "daemon"}, os.Environ())
}

// called reports whether a file exists at path, without following a link.
func called(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

// callOff tells a launch step of the sandbox's run that has not written
// its launch file yet to refuse.
func callOff(m *markerFile) error {
	f, err := os.OpenFile(m.offPath(), os.O_CREATE|os.O_WRONLY|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return fmt.Errorf("calling the launch off: %w", err)
	}
	_, werr := f.WriteString(m.Run)
	if err := f.Close(); err != nil {
		return err
	}
	return werr
}

// readLaunch reads the launch file of the marker's run; the caller has
// checked the layout.
func readLaunch(m *markerFile) (launchRecord, bool) {
	raw, err := readOwnFile(m.launchPath())
	if err != nil {
		return launchRecord{}, false
	}
	var rec launchRecord
	if json.Unmarshal(raw, &rec) != nil || rec.PID <= 1 || rec.Run != m.Run {
		return launchRecord{}, false
	}
	return rec, true
}

// daemonRows is the sandbox's helper if it runs: the process the launch
// file of this run names, alive with that very start time.
func daemonRows(m *markerFile) []procRow {
	rec, ok := readLaunch(m)
	if !ok {
		return nil
	}
	table, err := procTable()
	if err != nil {
		return nil
	}
	if row, ok := table[rec.PID]; ok && row.started.Unix() == rec.Started {
		return []procRow{row}
	}
	return nil
}

// signalHelper signals the helper the launch file names, once: its whole
// process group when it still leads the session it was started in (we
// started it with Setsid, so that group is ours), else by its pid alone.
// Its start time is checked first.
func signalHelper(row procRow, sig syscall.Signal) {
	table, err := procTable()
	if err != nil {
		return
	}
	if now, ok := table[row.pid]; !ok || !now.started.Equal(row.started) {
		return
	}
	if sid, err := unix.Getsid(row.pid); err == nil && sid == row.pid {
		_ = syscall.Kill(-row.pid, sig)
		return
	}
	_ = syscall.Kill(row.pid, sig)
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
