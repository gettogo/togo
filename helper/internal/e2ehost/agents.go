package e2ehost

import (
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// stopAgentProcesses ends the processes started from the sandbox's bin
// folder that are still running: the helper starts an agent's own server in a
// process group of its own, to outlive the helper as the real ones do, so
// neither the daemon's exit nor the tmux server's takes it down. Only
// processes whose executable lies under this sandbox's bin folder are
// touched. SIGTERM first, SIGKILL after three seconds.
func stopAgentProcesses(st *Stage) {
	pids := processesStartedFrom(st.BinDir)
	if len(pids) == 0 {
		return
	}
	signal := func(sig syscall.Signal) {
		for _, pid := range pids {
			if pgid, err := syscall.Getpgid(pid); err == nil && pgid == pid {
				_ = syscall.Kill(-pid, sig)
			}
			_ = syscall.Kill(pid, sig)
		}
	}
	signal(syscall.SIGTERM)
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if len(processesStartedFrom(st.BinDir)) == 0 {
			return
		}
	}
	signal(syscall.SIGKILL)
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
