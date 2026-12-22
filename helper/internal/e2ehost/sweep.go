package e2ehost

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// lockName marks a folder as one of this tool's sandboxes. The host holds an
// exclusive lock on it for as long as it runs.
const lockName = "host.lock"

func execLookPath(name string) (string, error) { return exec.LookPath(name) }

// Sweep removes the leftovers of earlier runs under base: sandboxes with the
// tool's lock file that no live host holds, older than minAge, together with
// their daemon and tmux server. Folders without the lock file are not ours
// and are never touched. It returns how many it removed.
func Sweep(base, tmuxBin, realHome string, minAge time.Duration, log io.Writer) int {
	entries, _ := filepath.Glob(filepath.Join(base, DirPrefix+"*"))
	removed := 0
	for _, dir := range entries {
		fi, err := os.Lstat(dir)
		if err != nil || !fi.IsDir() || time.Since(fi.ModTime()) < minAge {
			continue
		}
		lock, err := os.OpenFile(filepath.Join(dir, lockName), os.O_RDWR, 0)
		if err != nil {
			continue
		}
		if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
			lock.Close() // a live host owns it
			continue
		}
		st := NewStage(base, strings.TrimPrefix(filepath.Base(dir), DirPrefix), tmuxBin)
		if err := Guard(st, realHome); err != nil {
			lock.Close()
			if log != nil {
				fmt.Fprintf(log, "togo-e2e-host: sweep skips %s: %v\n", dir, err)
			}
			continue
		}
		teardown(NewRunner(st), st, func(f string, a ...any) {
			if log != nil {
				fmt.Fprintf(log, "togo-e2e-host: sweep: "+f+"\n", a...)
			}
		})
		err = os.RemoveAll(dir)
		lock.Close()
		if err != nil {
			if log != nil {
				fmt.Fprintf(log, "togo-e2e-host: sweep: removing %s: %v\n", dir, err)
			}
			continue
		}
		removed++
	}
	return removed
}

// SweepDefault is Sweep with the defaults of the command line: sandboxes
// under /tmp, the real tmux and home directory, and a five second age limit.
func SweepDefault(log io.Writer) (int, error) {
	tmuxBin, err := lookTmux()
	if err != nil {
		return 0, err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return 0, err
	}
	return Sweep("/tmp", tmuxBin, home, 5*time.Second, log), nil
}
