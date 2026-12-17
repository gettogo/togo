package session_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/session"
	"github.com/gettogo/togo/helper/internal/wire"
)

// runCounter writes a stand-in agent that appends "<TOGO_SESSION> <args>"
// to runs in its folder each time it runs, and exits 1.
func runCounter(t *testing.T, dir string) string {
	t.Helper()
	p := filepath.Join(dir, "agent")
	script := "#!/bin/sh\nprintf '%s %s\\n' \"$TOGO_SESSION\" \"$*\" >> \"$(dirname \"$0\")/runs\"\nexit 1\n"
	if err := os.WriteFile(p, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func waitRuns(t *testing.T, dir string, n int) []string {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); ; {
		b, _ := os.ReadFile(filepath.Join(dir, "runs"))
		if lines := strings.Split(strings.TrimSpace(string(b)), "\n"); len(b) > 0 && len(lines) >= n {
			return lines
		}
		if time.Now().After(deadline) {
			t.Fatalf("the agent ran fewer than %d times: %q", n, b)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// waitAgent waits until the session's pane shows its agent gone, or
// running when gone is false.
func waitAgent(t *testing.T, s *session.Service, id string, gone bool) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); ; {
		if g, err := s.AgentGone(context.Background(), id); err == nil && g == gone {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the pane never showed the agent gone=%v", gone)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestRelaunchRespawnsSameIDAndBib(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	s := newService(t)
	dir := realpath(t, t.TempDir())
	created := mustCreate(t, s, session.CreateOpts{Agent: wire.AgentCustom, Program: runCounter(t, dir), Args: []string{"--flag", "a b;"}, Cwd: dir})
	waitRuns(t, dir, 1)
	waitAgent(t, s, created.ID, true)
	got, err := s.Relaunch(context.Background(), created.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	runs := waitRuns(t, dir, 2)
	want := created.ID + " --flag a b;"
	if len(runs) != 2 || runs[0] != want || runs[1] != want {
		t.Fatalf("runs %q, want two of %q", runs, want)
	}
	if got.ID != created.ID || *got.Bib != *created.Bib || got.Name != created.Name || got.Cwd != dir ||
		strings.Join(got.Command, "|") != strings.Join(created.Command, "|") {
		t.Fatalf("relaunched %+v, created %+v", got, created)
	}
	if n := len(mustList(t, s)); n != 1 {
		t.Fatalf("%d sessions after relaunch", n)
	}
}

// A live agent is never killed, whatever status the session reads: a
// usage limit leaves Claude running at its prompt with the session failed.
func TestRelaunchRefusesRunning(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	s := newService(t)
	s.Path = fakeBin(t, "claude")
	created := mustCreate(t, s, session.CreateOpts{Agent: "claude"})
	waitAgent(t, s, created.ID, false)
	if _, err := s.Relaunch(context.Background(), created.ID, nil); !errors.Is(err, session.ErrRunning) {
		t.Fatalf("err %v, want ErrRunning", err)
	}
}

func TestRelaunchUnmanaged(t *testing.T) {
	s := newService(t)
	if _, err := s.Relaunch(context.Background(), "u_6d79", nil); !errors.Is(err, session.ErrNotManaged) {
		t.Fatalf("err %v, want ErrNotManaged", err)
	}
	if _, err := s.Relaunch(context.Background(), "s_bbbbbbbbbb", nil); !errors.Is(err, session.ErrNotFound) {
		t.Fatalf("err %v, want ErrNotFound", err)
	}
}

// TestRelaunchChecksProgramAgain: a program removed since the session
// started is not installed, and nothing runs.
func TestRelaunchChecksProgramAgain(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	s := newService(t)
	dir := realpath(t, t.TempDir())
	prog := runCounter(t, dir)
	created := mustCreate(t, s, session.CreateOpts{Agent: wire.AgentCustom, Program: prog, Cwd: dir})
	waitRuns(t, dir, 1)
	waitAgent(t, s, created.ID, true)
	if err := os.Rename(prog, prog+".gone"); err != nil {
		t.Fatal(err)
	}
	_, err := s.Relaunch(context.Background(), created.ID, nil)
	if reason(t, err) != wire.ReasonNotInstalled {
		t.Fatalf("reason %q, want not_installed", reason(t, err))
	}
}

// TestRelaunchShellSession: a plain shell has nothing to run again.
func TestRelaunchShellSession(t *testing.T) {
	s := newService(t)
	created := mustCreate(t, s, session.CreateOpts{})
	waitAgent(t, s, created.ID, true)
	var ipe *session.InvalidParamsError
	if _, err := s.Relaunch(context.Background(), created.ID, nil); !errors.As(err, &ipe) {
		t.Fatalf("err %v, want invalid params", err)
	}
}

// sessionExitStub is the rig's stand-in for the helper binary's
// session-exit subcommand. No daemon runs in these tests, so it records
// the exit in the session option the way the daemon does: the wrapper
// runs it just before execing the login shell.
func sessionExitStub(t *testing.T, s *session.Service) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "togo")
	script := "#!/bin/sh\n[ \"$1\" = session-exit ] || exit 0\n" +
		s.Tmux.Bin + " set-option -t \"$TOGO_SESSION\" @togo_exit " +
		"\"{\\\"status\\\":\\\"ended\\\",\\\"exit\\\":{\\\"code\\\":$2,\\\"reason\\\":\\\"exit\\\"}}\" 2>/dev/null\n"
	if err := os.WriteFile(p, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

// goneSettled waits until the pane reads gone ten checks in a row: the
// wrapper's own last command can show briefly as it hands the pane to
// the login shell, and Relaunch acts on what holds after that.
func goneSettled(t *testing.T, s *session.Service, id string) {
	t.Helper()
	n := 0
	for deadline := time.Now().Add(3 * time.Second); n < 10; {
		g, err := s.AgentGone(context.Background(), id)
		if err != nil {
			t.Fatal(err)
		}
		if g {
			n++
		} else {
			n = 0
		}
		if time.Now().After(deadline) {
			t.Fatal("the pane never settled on the agent being gone")
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// startPaneChild has the login shell that took the pane run a command,
// typed in like a person's: that command is a child of the pane's own
// process and is nobody's agent.
func startPaneChild(t *testing.T, s *session.Service, id, cmd string) {
	t.Helper()
	tmuxOut(t, s.Tmux, "send-keys", "-t", "="+id+":", cmd, "Enter")
}

// paneChildRuns waits until the given process shows on the pane's
// terminal: the typed command is running there, so any check that the
// pane still reads ended was made while something ran in it.
func paneChildRuns(t *testing.T, s *session.Service, id, name string) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); ; {
		fg, err := s.Tmux.Foreground(context.Background(), id)
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range fg.Foreground {
			if p.Name == name {
				return
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("no %q ever ran on the pane's terminal", name)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// TestRelaunchWaitsOutLoginShellStartUp: after its agent is gone the
// wrapper hands the pane to a login shell, and the shell's own start-up
// can hold the terminal for a moment. Relaunch looks again while that
// lasts and still starts the session's program; under load the busy pane
// used to make it answer "the agent is stopped".
func TestRelaunchWaitsOutLoginShellStartUp(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	dir := realpath(t, t.TempDir())
	s := newService(t)
	prog := filepath.Join(dir, "agent")
	script := "#!/bin/sh\nprintf \"1\\n\" >> \"" + dir + "/runs\"\n"
	if err := os.WriteFile(prog, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	created := mustCreate(t, s, session.CreateOpts{Agent: wire.AgentCustom, Program: prog, Cwd: dir})
	waitRuns(t, dir, 1)
	goneSettled(t, s, created.ID)
	startPaneChild(t, s, created.ID, "sleep 0.4")
	paneChildRuns(t, s, created.ID, "sleep") // the wait-out starts on a busy pane, like the flake
	if err := os.Rename(prog, prog+".gone"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Relaunch(context.Background(), created.ID, nil); reason(t, err) != wire.ReasonNotInstalled {
		t.Fatalf("reason %q, want not_installed (%v)", reason(t, err), err)
	}
}

// TestRelaunchNeverKillsProgramInLoginShell: a person who started
// something in the pane after the agent ended owns that terminal. The
// agent's exit is reported, so the session reads ended, but Relaunch
// still refuses to respawn over the person's program and leaves it
// running: the exit record is no one's permission to kill.
func TestRelaunchNeverKillsProgramInLoginShell(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	dir := realpath(t, t.TempDir())
	s := newService(t)
	s.TogoPath = sessionExitStub(t, s) // the run reports its exit, as in production
	prog := filepath.Join(dir, "agent")
	script := "#!/bin/sh\nprintf \"1\\n\" >> \"" + dir + "/runs\"\n"
	if err := os.WriteFile(prog, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	created := mustCreate(t, s, session.CreateOpts{Agent: wire.AgentCustom, Program: prog, Cwd: dir})
	waitRuns(t, dir, 1)
	goneSettled(t, s, created.ID)
	startPaneChild(t, s, created.ID, "sleep 30")
	paneChildRuns(t, s, created.ID, "sleep")
	if _, err := s.Relaunch(context.Background(), created.ID, nil); !errors.Is(err, session.ErrRunning) {
		t.Fatalf("err %v, want ErrRunning", err)
	}
	paneChildRuns(t, s, created.ID, "sleep") // the person's program is still running
}

// TestRelaunchClearsTheOldExit: a relaunch starts a fresh run in a pane
// with a new process id, so the exit the previous run reported is cleared
// with the fresh run instead of outliving it.
func TestRelaunchClearsTheOldExit(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	dir := realpath(t, t.TempDir())
	s := newService(t)
	s.TogoPath = sessionExitStub(t, s)
	prog := filepath.Join(dir, "agent")
	script := "#!/bin/sh\ncd \"" + dir + "\"\nn=$( [ -f runs ] && wc -l < runs || echo 0 )\nprintf 'x\\n' >> runs\n[ \"$n\" -eq 0 ] && exit 0\nsleep 40\n"
	if err := os.WriteFile(prog, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	created := mustCreate(t, s, session.CreateOpts{Agent: wire.AgentCustom, Program: prog, Cwd: dir})
	waitRuns(t, dir, 1)
	goneSettled(t, s, created.ID)
	if _, err := s.Relaunch(context.Background(), created.ID, nil); err != nil {
		t.Fatal(err)
	}
	waitRuns(t, dir, 2)
	waitAgent(t, s, created.ID, false)
	if o := tmuxOut(t, s.Tmux, "display-message", "-p", "-t", "="+created.ID+":", "#{@togo_exit}"); o != "" {
		t.Fatalf("the relaunched pane still holds the old exit %q", o)
	}
}
