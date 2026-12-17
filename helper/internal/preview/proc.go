package preview

import (
	"bufio"
	"bytes"
	"context"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// procRow is one process snapshot: its pid, parent, and start time.
type procRow struct {
	pid, ppid int
	started   time.Time
}

// psBin is the system's ps by a fixed path, so a teardown does not
// depend on the caller's PATH.
func psBin() string {
	for _, p := range []string{"/bin/ps", "/usr/bin/ps"} {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return "ps"
}

// runPs runs ps with the C locale and in UTC - lstart is then English
// and in one zone whatever the caller's TZ - with a bound on how long it
// may take.
func runPs(args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, psBin(), args...)
	cmd.Env = []string{"LC_ALL=C", "TZ=UTC0", "PATH=/usr/bin:/bin"}
	return cmd.Output()
}

// procTable reads the whole process table once: pid, ppid and start time
// for every live process. Zombies are left out: they run nothing and
// only wait for their parent.
func procTable() (map[int]procRow, error) {
	out, err := runPs("-axo", "pid=,ppid=,stat=,lstart=")
	if err != nil {
		return nil, err
	}
	rows := make(map[int]procRow, 512)
	sc := bufio.NewScanner(bytes.NewReader(out))
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) < 8 {
			continue
		}
		pid, err1 := strconv.Atoi(fields[0])
		ppid, err2 := strconv.Atoi(fields[1])
		if err1 != nil || err2 != nil || strings.HasPrefix(fields[2], "Z") {
			continue
		}
		started, err := time.ParseInLocation("Mon Jan 2 15:04:05 2006",
			strings.Join(fields[3:8], " "), time.UTC)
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
	out, err := runPs("-p", strconv.Itoa(pid), "-o", "command=")
	return row.started, strings.TrimSpace(string(out)), err == nil
}

// signalIfSame signals a process only if it is still alive with exactly
// the start time it was collected with: in the seconds before the last
// signal, its pid may have gone to a stranger. Signal 0 only asks.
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
