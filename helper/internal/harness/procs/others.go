package procs

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// psProc is one line of `ps -o pid=,uid=,stat=,command=`.
type psProc struct {
	pid, uid int // uid -1 when ps could not say
	stat     string
	command  string
}

// parsePSUser reads `ps -A -o pid=,uid=,stat=,command=` output, as macOS
// and procps print it.
func parsePSUser(out string) []psProc {
	var procs []psProc
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		if len(f) < 4 {
			continue
		}
		pid, err1 := strconv.Atoi(f[0])
		uid, err2 := strconv.Atoi(f[1])
		if err1 != nil || err2 != nil {
			continue
		}
		procs = append(procs, psProc{pid: pid, uid: uid, stat: f[2], command: strings.Join(f[3:], " ")})
	}
	return procs
}

// listProcs lists every process with its user and state; with a ps that
// cannot print them (BusyBox) the user is unknown (-1) and the state "".
func listProcs(ctx context.Context) ([]psProc, error) {
	if out, err := run(ctx, "ps", "-A", "-o", "pid=,uid=,stat=,command="); err == nil {
		if procs := parsePSUser(string(out)); len(procs) > 0 {
			return procs, nil
		}
	}
	out, err := run(ctx, "ps", "-A", "-o", "pid=,command=")
	if err != nil {
		return nil, err
	}
	var procs []psProc
	for _, line := range strings.Split(string(out), "\n") {
		f := strings.Fields(line)
		if len(f) < 2 {
			continue
		}
		if pid, err := strconv.Atoi(f[0]); err == nil {
			procs = append(procs, psProc{pid: pid, uid: -1, command: strings.Join(f[1:], " ")})
		}
	}
	return procs, nil
}

// neighbours are the pids of processes running one of commands that could
// write this user's agent records: not in the session's tree, not a
// zombie, and run by this user. Another user's agent keeps its records
// elsewhere, root's too: were it counted, one in a container or a service
// would be a neighbour for good, as its folder can never be read.
func neighbours(procs []psProc, commands []string, own map[int]bool) []int {
	me := os.Getuid()
	var b strings.Builder
	for _, p := range procs {
		if own[p.pid] || strings.HasPrefix(p.stat, "Z") || p.uid >= 0 && p.uid != me {
			continue
		}
		fmt.Fprintf(&b, "%d %s\n", p.pid, p.command)
	}
	return MatchCommands(b.String(), commands)
}

// retryUnknown is how long Others waits before it asks once more about a
// process whose folder could not be read: it may be starting or ending.
const retryUnknown = 100 * time.Millisecond

// Others reports whether a process running one of commands has cwd as its
// working directory and could be a neighbour of the session (neighbours).
// It is an error when the tree or the processes cannot be listed, or when
// the folder of one of them cannot be read twice: the caller must then
// treat the answer as unknown.
func (s Session) Others(ctx context.Context, commands []string, cwd string) (bool, error) {
	tree := s.Tree(ctx)
	if len(tree) == 0 {
		return false, errors.New("procs: session tree unknown")
	}
	own := map[int]bool{}
	for _, p := range tree {
		own[p] = true
	}
	want := resolveDir(cwd)
	var unknown []int
	for try := 0; try < 2; try++ {
		if try > 0 {
			select {
			case <-ctx.Done():
				return false, ctx.Err()
			case <-time.After(retryUnknown):
			}
		}
		procs, err := listProcs(ctx)
		if err != nil {
			return false, err
		}
		pids := neighbours(procs, commands, own)
		if try > 0 {
			// Only the ones not known the first time are asked again.
			pids = intersect(pids, unknown)
		}
		if len(pids) == 0 {
			return false, nil
		}
		dirs, err := workingDirs(ctx, pids)
		if err != nil {
			return false, err
		}
		unknown = unknown[:0]
		for _, p := range pids {
			d, ok := dirs[p]
			if !ok {
				unknown = append(unknown, p)
				continue
			}
			if resolveDir(d) == want {
				return true, nil
			}
		}
		if len(unknown) == 0 {
			return false, nil
		}
	}
	return false, fmt.Errorf("procs: the folder of process %d cannot be read", unknown[0])
}

func intersect(a, b []int) []int {
	in := map[int]bool{}
	for _, x := range b {
		in[x] = true
	}
	var out []int
	for _, x := range a {
		if in[x] {
			out = append(out, x)
		}
	}
	return out
}

// tool is the path of a system program that may lie outside the PATH the
// helper was given (lsof is in /usr/sbin on macOS).
func tool(name string) string {
	if p, err := exec.LookPath(name); err == nil {
		return p
	}
	for _, dir := range []string{"/usr/sbin", "/usr/bin", "/sbin", "/bin"} {
		p := dir + "/" + name
		if st, err := os.Stat(p); err == nil && st.Mode().IsRegular() && st.Mode()&0o111 != 0 {
			return p
		}
	}
	return name
}
