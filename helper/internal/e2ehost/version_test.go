package e2ehost

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/gettogo/togo/helper/internal/standin"
)

type adapterDescription struct {
	Adapter struct {
		ID             string `json:"id"`
		HarnessVersion string `json:"harnessVersion"`
		Untested       bool   `json:"untested"`
	} `json:"adapter"`
}

func describe(c *rpcOverSSH, id string) adapterDescription {
	var d adapterDescription
	c.call("harness.describe", map[string]any{"id": id}, &d)
	return d
}

func createWithVersion(t *testing.T, h *Host, agent, version string) string {
	t.Helper()
	out := h.api(t, "POST", "/session", `{"agent":"`+agent+`","version":"`+version+`"}`)
	var id string
	json.Unmarshal(out["id"], &id)
	if id == "" {
		t.Fatalf("no session id: %s", out["id"])
	}
	return id
}

// A reported omp version past the adapter's range is one the helper was not
// tested with: it says so (untested) and the chat still works, because omp's
// adapter reads a newer major version for as long as the session files
// keep their format.
func TestReportedOMPVersionIsUntestedAndChatWorks(t *testing.T) {
	h, _ := startHostWith(t, buildCommand(t, "togo-standin"))
	c := appConnection(t, h)
	id := createWithVersion(t, h, "omp", "99.0.0")
	chat(t, c, id)
	d := describe(c, id)
	if d.Adapter.ID != "omp" || d.Adapter.HarnessVersion != "99.0.0" || !d.Adapter.Untested {
		t.Fatalf("adapter = %+v, want omp 99.0.0 untested", d.Adapter)
	}
	send(c, id, "hello from a newer omp")
	waitUntil(t, "the echo", func() bool { return holds(chat(t, c, id), "assistant", "Echo: hello from a newer omp") != nil })

	// The next session without a version reports the default again.
	plain := h.newAgentSession(t, "omp")
	chat(t, c, plain)
	if d := describe(c, plain); d.Adapter.HarnessVersion != standin.OMPVersion || d.Adapter.Untested {
		t.Errorf("default session adapter = %+v, want %s tested", d.Adapter, standin.OMPVersion)
	}
}

// An OpenCode 2.x version shows as reported; within 2.x it is never
// untested, because opencode2.yaml's range is >=2 <3.
func TestReportedOpenCodeVersionShows(t *testing.T) {
	h, _ := startHostWith(t, buildCommand(t, "togo-standin"))
	c := appConnection(t, h)
	id := createWithVersion(t, h, "opencode", "2.9.0")
	chat(t, c, id)
	if d := describe(c, id); d.Adapter.ID != "opencode2" || d.Adapter.HarnessVersion != "2.9.0" || d.Adapter.Untested {
		t.Errorf("adapter = %+v, want opencode2 2.9.0, tested", d.Adapter)
	}
}

func TestSessionRefusesABadVersion(t *testing.T) {
	h, _ := startHostWith(t, buildCommand(t, "togo-standin"))
	for _, body := range []string{
		`{"agent":"omp","version":"newer"}`,
		`{"agent":"omp","version":"1.2"}`,
		`{"agent":"shell","version":"1.2.3"}`,
		`{"version":"1.2.3"}`,
	} {
		if status, _ := h.ctlDo(t, "POST", "/session", body, h.contract.Control.Token); status != http.StatusBadRequest {
			t.Errorf("POST /session %s = %d, want 400", body, status)
		}
	}
}
