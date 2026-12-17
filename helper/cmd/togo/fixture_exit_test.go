package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/gettogo/togo/helper/internal/harness/procs"
	"github.com/gettogo/togo/helper/internal/wire"
)

// Leave the stand-in's server alone, just as a real client does. Running
// the stand-in's terminal too would let the terminal stop the server.
func TestFixtureStopsAnOpenCodeServerWithoutItsTerminal(t *testing.T) {
	var server fixtureProcess
	t.Run("owner", func(t *testing.T) {
		home := openCodeHome(t)
		root := os.Getenv("HOME")
		// Keep the real stand-in's version and server, but give the
		// terminal no cleanup code. Only the fixture can stop the server.
		bin := filepath.Join(root, "bin", "opencode")
		if err := os.Mkdir(bin+".d", 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(bin, filepath.Join(bin+".d", "opencode")); err != nil {
			t.Fatal(err)
		}
		const shim = `#!/bin/sh
case "$1" in
serve|--version) exec "$0.d/opencode" "$@" ;;
*) exec sleep 60 ;;
esac
`
		if err := os.WriteFile(bin, []byte(shim), 0700); err != nil {
			t.Fatal(err)
		}
		runWorkspaceDaemon(t, home, true)
		awaitWorkspace(t, home)
		w := dialWorkspace(t, home)
		var sess struct{ ID string }
		w.must("session.create", wire.SessionCreateParams{Agent: "opencode", Cwd: root, Muted: true}, &sess)
		data, err := os.ReadFile(filepath.Join(home, "run", "harness", sess.ID+".json"))
		if err != nil {
			t.Fatal(err)
		}
		var record struct{ Server fixtureProcess }
		if json.Unmarshal(data, &record) != nil {
			t.Fatal("no endpoint record")
		}
		server = liveProcess(t, record.Server.PID)
		if server != record.Server {
			t.Fatal("server identity changed")
		}
	})
	if server.PID > 1 {
		server.stopped(t)
	}
}

// A daemon can leave its own private tmux running even when the test
// never asked for a tmuxtest client.
func TestFixtureStopsTheDaemonsPrivateTmux(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux not installed")
	}
	var server fixtureProcess
	t.Run("owner", func(t *testing.T) {
		shortHome(t)
		t.Setenv("TMUX", "")
		out, err := exec.Command("tmux", "-L", os.Getenv("TOGO_TMUX_LABEL"), "-f", "/dev/null", "new-session", "-ds", "fixture", "sleep 30", ";", "display-message", "-p", "#{pid}").Output()
		if err != nil {
			t.Fatal(err)
		}
		pid, err := strconv.Atoi(strings.TrimSpace(string(out)))
		if err != nil {
			t.Fatal(err)
		}
		server = liveProcess(t, pid)
	})
	if server.PID > 1 {
		server.stopped(t)
	}
}

func liveProcess(t *testing.T, pid int) fixtureProcess {
	t.Helper()
	if pid <= 1 {
		t.Fatal("missing fixture process")
	}
	birth, err := procs.Birth(pid)
	if err != nil {
		t.Fatal(err)
	}
	return fixtureProcess{pid, birth}
}
