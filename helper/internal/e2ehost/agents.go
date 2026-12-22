package e2ehost

import (
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/gettogo/togo/helper/internal/harness/procs"
)

// stopAgentProcesses ends the processes started from the sandbox's bin
// folder that are still running: the helper starts an agent's own server in a
// process group of its own, to outlive the helper as the real ones do, so
// neither the daemon's exit nor the tmux server's takes it down. Only
// processes whose executable lies under this sandbox's bin folder are
// touched.
func stopAgentProcesses(st *Stage) { stopProcesses(st.BinDir) }

// stopProcesses ends the processes started from a path under dir and waits
// for them. SIGTERM first, SIGKILL after three seconds.
func stopProcesses(dir string) {
	if len(processesStartedFrom(dir)) == 0 {
		return
	}
	// The processes are looked up again for each signal: one from the
	// first look may have ended and its pid gone to somebody else.
	signal := func(sig syscall.Signal) {
		for _, p := range identifiedFrom(dir) {
			p.Signal(sig, true)
		}
	}
	signal(syscall.SIGTERM)
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if len(processesStartedFrom(dir)) == 0 {
			return
		}
	}
	signal(syscall.SIGKILL)
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if len(processesStartedFrom(dir)) == 0 {
			return
		}
	}
}

// identifiedFrom is processesStartedFrom with each process's birth. A pid
// counts only if it is still in the list after its birth was read, so the
// birth is that of the process under dir.
func identifiedFrom(dir string) []procs.Identity {
	var out []procs.Identity
	for _, pid := range processesStartedFrom(dir) {
		if p, err := procs.Identify(pid); err == nil {
			out = append(out, p)
		}
	}
	still := processesStartedFrom(dir)
	return slices.DeleteFunc(out, func(p procs.Identity) bool { return !slices.Contains(still, p.PID) })
}

// processesStartedFrom lists the pids of running processes whose command
// starts with a path under dir.
func processesStartedFrom(dir string) []int {
	out, err := exec.Command("ps", "-axo", "pid=,command=").Output()
	if err != nil {
		return nil
	}
	var pids []int
	for _, line := range strings.Split(string(out), "\n") {
		f := strings.Fields(line)
		if len(f) < 2 || !strings.HasPrefix(f[1], dir+"/") {
			continue
		}
		if pid, err := strconv.Atoi(f[0]); err == nil && pid > 1 {
			pids = append(pids, pid)
		}
	}
	return pids
}
