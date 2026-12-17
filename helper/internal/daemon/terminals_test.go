package daemon

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/session"
)

// The version command of an agent may never return. A stop ends it and
// does not wait for it: with one adapter for the agent (claude), with
// several that are each asked in turn (opencode), and while the hub's word
// of the session is what waits on it.
func TestStopEndsAHangingVersionCommand(t *testing.T) {
	for _, tt := range []struct {
		name, agent string
		published   bool
	}{
		{"one adapter", "claude", false},
		{"several adapters", "opencode", false},
		{"several adapters, from a session event", "opencode", true},
	} {
		t.Run(tt.name, func(t *testing.T) { stopWithHangingVersion(t, tt.agent, tt.published) })
	}
}

func stopWithHangingVersion(t *testing.T, agent string, published bool) {
	env := newRestartEnv(t)
	t.Setenv("TOGO_HOME", env.togoHome)
	prog := filepath.Join(env.bin, agent)
	script := `#!/bin/sh
if [ "$1" = --version ]; then
    printf '%s\n' "$$" > "$0.probe"
    exec /bin/sleep 300
fi
read -r line
`
	if err := os.WriteFile(prog, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	c := env.daemon(t)
	// Started without an endpoint, as by a helper that could not pick one:
	// nothing on disk names the adapter.
	args, vars := session.EndpointArgs, session.EndpointEnv
	session.EndpointArgs, session.EndpointEnv = nil, nil
	t.Cleanup(func() { session.EndpointArgs, session.EndpointEnv = args, vars })
	s, err := c.API.Sessions.Create(t.Context(), session.CreateOpts{Agent: agent, Cwd: "~/proj", Muted: true})
	if err != nil {
		t.Fatal(err)
	}
	waitAgentRunning(t, c.API.Sessions, s.ID)

	var pid int
	probing := func() bool {
		b, err := os.ReadFile(prog + ".probe")
		if err != nil || !strings.HasSuffix(string(b), "\n") {
			return false
		}
		pid, err = strconv.Atoi(strings.TrimSpace(string(b)))
		return err == nil && pid > 0
	}
	announced := make(chan struct{})
	if published {
		go func() { defer close(announced); c.Hub.PublishSession(s) }()
		waitFor(t, probing)
	} else {
		close(announced)
	}
	term := c.WatchTerminals()
	finish := c.Start(t.Context())
	stopped := make(chan struct{})
	stop := func() {
		defer close(stopped)
		c.StopWatchingTerminals(term)
		finish(nil)
	}
	started := false
	t.Cleanup(func() {
		if !started {
			stop()
		}
		<-stopped
		<-announced
		c.Harness.Unload(s.ID)
	})
	waitFor(t, probing)
	if err := syscall.Kill(pid, 0); err != nil {
		t.Fatalf("the version command was not running before the stop: %v", err)
	}

	const limit = 2 * time.Second
	start := time.Now()
	started = true
	go stop()
	select {
	case <-stopped:
	case <-time.After(limit):
		t.Fatalf("the stop still waits on the version command after %v", limit)
	}
	// Another probe may have followed the one seen first.
	for probing() && !errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) {
		if time.Since(start) >= limit {
			t.Fatalf("the version command still runs %v after the stop began", limit)
		}
		time.Sleep(5 * time.Millisecond)
	}
}
