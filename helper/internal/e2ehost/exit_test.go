package e2ehost

import (
	"encoding/json"
	"net/http"
	"os/exec"
	"strconv"
	"strings"
	"testing"
)

func processCommand(pid int) (string, error) {
	out, err := exec.Command("ps", "-o", "command=", "-p", strconv.Itoa(pid)).Output()
	return string(out), err
}

// sessionStatus is the status the app reads for a session in session.list.
func sessionStatus(c *rpcOverSSH, id string) string {
	var listed struct {
		Sessions []struct {
			ID     string `json:"id"`
			Status string `json:"status"`
		} `json:"sessions"`
	}
	c.call("session.list", map[string]any{}, &listed)
	for _, s := range listed.Sessions {
		if s.ID == id {
			return s.Status
		}
	}
	return "missing"
}

func serverRuns(h *Host) bool {
	for _, p := range processesStartedFrom(h.stage.BinDir) {
		if cmd, _ := processCommand(p); strings.Contains(cmd, " serve ") {
			return true
		}
	}
	return false
}

func startAgentHost(t *testing.T, agent string) (*Host, string) {
	t.Helper()
	if agent == "opencode" {
		return startOpenCodeHost(t)
	}
	return startOMPHost(t)
}

// A prompt EXIT, sent from the phone, ends the stand-in cleanly and the
// helper then lists the session as ended. For OpenCode its server goes too.
func TestStandinExitPromptEndsTheSession(t *testing.T) {
	for _, agent := range []string{"omp", "opencode"} {
		t.Run(agent, func(t *testing.T) {
			h, id := startAgentHost(t, agent)
			c := appConnection(t, h)
			chat(t, c, id)
			if st := sessionStatus(c, id); st == "ended" || st == "failed" {
				t.Fatalf("status before EXIT = %s", st)
			}
			if agent == "opencode" && !serverRuns(h) {
				t.Fatal("no agent server runs before EXIT, so the check proves nothing")
			}
			send(c, id, "EXIT")
			waitUntil(t, "the session is ended", func() bool { return sessionStatus(c, id) == "ended" })
			if agent == "opencode" {
				waitUntil(t, "the agent's server has stopped", func() bool { return !serverRuns(h) })
			}
		})
	}
}

// POST /agent/exit does the same without a prompt, also while a turn runs.
func TestAgentExitRouteEndsTheSession(t *testing.T) {
	for _, agent := range []string{"omp", "opencode"} {
		t.Run(agent, func(t *testing.T) {
			h, id := startAgentHost(t, agent)
			c := appConnection(t, h)
			chat(t, c, id)
			send(c, id, "SLOW 20")
			waitUntil(t, "the turn runs", func() bool { return turnRunning(chat(t, c, id)) })
			if agent == "opencode" && !serverRuns(h) {
				t.Fatal("no agent server runs before the exit, so the check proves nothing")
			}
			h.api(t, "POST", "/agent/exit", `{"session":"`+id+`"}`)
			waitUntil(t, "the session is ended", func() bool { return sessionStatus(c, id) == "ended" })
			if agent == "opencode" {
				waitUntil(t, "the agent's server has stopped", func() bool { return !serverRuns(h) })
			}
		})
	}
}

func TestAgentExitRouteRefusesBadInput(t *testing.T) {
	h, _ := startHost(t)
	for body, want := range map[string]int{
		`{"session":"../x"}`:      http.StatusBadRequest,
		`{"session":""}`:          http.StatusBadRequest,
		`not json`:                http.StatusBadRequest,
		`{"session":"s_nosuch0"}`: http.StatusNotFound,
	} {
		if status, out := h.ctlDo(t, "POST", "/agent/exit", body, h.contract.Control.Token); status != want {
			var msg string
			json.Unmarshal(out["error"], &msg)
			t.Errorf("POST /agent/exit %s = %d (%s), want %d", body, status, msg, want)
		}
	}
}
