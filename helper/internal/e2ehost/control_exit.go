package e2ehost

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// agentExit ends the stand-in agent of a session without a prompt: it sends
// SIGTERM to the stand-in processes on the session pane's terminal, which
// the stand-in takes as a request to quit, with status 0. The helper then
// sees the session end as it does when a person quits the agent.
func (c *control) agentExit(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Session string `json:"session"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&in); err != nil {
		fail(w, http.StatusBadRequest, err)
		return
	}
	if !sessionID.MatchString(in.Session) {
		fail(w, http.StatusBadRequest, errors.New("session must be a session id"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	tmux, err := c.h.run.Tmux(ctx, "display-message", "-p", "-t", "="+in.Session+":", "#{pane_tty}")
	if err != nil {
		fail(w, http.StatusInternalServerError, err)
		return
	}
	out, err := tmux.Output()
	tty := strings.TrimPrefix(strings.TrimSpace(string(out)), "/dev/")
	if err != nil || tty == "" {
		fail(w, http.StatusNotFound, errors.New("no such session pane"))
		return
	}
	ps, err := c.h.run.Command(ctx, "ps", "-t", tty, "-o", "pid=,command=")
	if err != nil {
		fail(w, http.StatusInternalServerError, err)
		return
	}
	out, err = ps.Output()
	if err != nil {
		fail(w, http.StatusNotFound, errors.New("no agent process runs in the session"))
		return
	}
	pids := standinPIDs(string(out))
	if len(pids) == 0 {
		fail(w, http.StatusNotFound, errors.New("no agent process runs in the session"))
		return
	}
	for _, pid := range pids {
		_ = syscall.Kill(pid, syscall.SIGTERM)
	}
	reply(w, http.StatusOK, map[string]any{"ok": true})
}

// standinPIDs picks the stand-in agent processes out of ps output of
// "pid command" lines: those started as omp, opencode or togo-standin. The
// pane's shell and anything else on its terminal are left alone.
func standinPIDs(psOut string) []int {
	names := append([]string{"togo-standin"}, standinAgents...)
	var pids []int
	for _, line := range strings.Split(psOut, "\n") {
		f := strings.Fields(line)
		if len(f) < 2 || !slices.Contains(names, filepath.Base(f[1])) {
			continue
		}
		if pid, err := strconv.Atoi(f[0]); err == nil && pid > 1 {
			pids = append(pids, pid)
		}
	}
	return pids
}
