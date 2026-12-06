package session_test

import (
	"bytes"
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/session"
	"github.com/gettogo/togo/helper/internal/tmux"
)

// attachTerminal attaches a terminal client to the session, as the phone
// does, and returns the writer of what that terminal types. tmux reads user
// keys only from an attached client's terminal, so send-keys cannot stand
// in for it. script(1) provides the terminal.
func attachTerminal(t *testing.T, c *tmux.Client, name string) io.Writer {
	t.Helper()
	bin, err := exec.LookPath("script")
	if err != nil {
		t.Skip("script not on PATH")
	}
	argv := append(append([]string{c.Bin}, c.Socket...), "attach-session", "-t", "="+name)
	var cmd *exec.Cmd
	if runtime.GOOS == "linux" {
		cmd = exec.Command(bin, "-qfc", strings.Join(argv, " "), "/dev/null")
	} else {
		cmd = exec.Command(bin, append([]string{"-q", "/dev/null"}, argv...)...)
	}
	cmd.Env = append(os.Environ(), "TERM=xterm-256color", "TMUX=")
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stdout, cmd.Stderr = io.Discard, io.Discard
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = in.Close()
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	waitFor(t, func() bool {
		return wheelTmux(t, c, "list-clients", "-F", "#{client_name}") != ""
	}, "terminal attached")
	return in
}

// typedInto starts a session whose program writes every byte it receives
// to a file, and returns that file.
func typedInto(t *testing.T, c *tmux.Client, name string) string {
	t.Helper()
	file := filepath.Join(t.TempDir(), "typed")
	if err := c.NewSession(context.Background(), tmux.NewSessionOpts{
		Name: name, Dir: t.TempDir(),
		Command: []string{"sh", "-c", `stty raw -echo; exec cat > "$0"`, file},
	}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { _, err := os.Stat(file); return err == nil }, "program started")
	return file
}

func inMode(t *testing.T, c *tmux.Client, name string) bool {
	t.Helper()
	return wheelTmux(t, c, "display-message", "-p", "-t", "="+name+":", "#{pane_in_mode}") != "0"
}

// checkScrollExit types the exit sequence and text in one write, as the
// app does, with the pane scrolled back and then live, in both copy-mode
// key tables and with the prefix key pending.
func checkScrollExit(t *testing.T, c *tmux.Client, name, file string, term io.Writer) {
	t.Helper()
	text := []byte("qq paste caf\xc3\xa9")
	typed := func(what string) {
		t.Helper()
		before, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := term.Write(append([]byte(session.ScrollbackExit), text...)); err != nil {
			t.Fatal(err)
		}
		var got []byte
		waitFor(t, func() bool {
			all, _ := os.ReadFile(file)
			got = all[len(before):]
			return len(got) >= len(text)
		}, what+": text reached the program")
		if !bytes.Equal(got, text) {
			t.Fatalf("%s: program received %q, want %q", what, got, text)
		}
		if inMode(t, c, name) {
			t.Fatalf("%s: pane is still scrolled back", what)
		}
	}
	for _, keys := range []string{"emacs", "vi"} {
		wheelTmux(t, c, "set-option", "-wg", "mode-keys", keys)
		wheelTmux(t, c, "copy-mode", "-t", "="+name+":")
		if !inMode(t, c, name) {
			t.Fatalf("%s: pane did not enter copy mode", keys)
		}
		typed(keys + " scrolled back")
		typed(keys + " live")
	}
	// Copy mode entered over view-mode, which shows what run-shell printed:
	// the pane is two modes deep and both must go.
	wheelTmux(t, c, "run-shell", "-t", "="+name+":", "echo output")
	wheelTmux(t, c, "copy-mode", "-t", "="+name+":")
	if got := wheelTmux(t, c, "display-message", "-p", "-t", "="+name+":", "#{pane_in_mode}"); got != "2" {
		t.Fatalf("pane is %s modes deep, want 2", got)
	}
	typed("two modes deep")

	// The first byte of the key arrives alone, as a connection may deliver it.
	// What is tested is that tmux puts the key back together inside its
	// wait. The wait is made long here so a slow machine cannot stretch the
	// gap past it; the shipped value is checked by the callers.
	if v := wheelTmux(t, c, "display-message", "-p", "#{version}"); session.TmuxAtLeast(v, 3, 4) {
		shipped := wheelTmux(t, c, "show-options", "-sv", "escape-time")
		wheelTmux(t, c, "set-option", "-s", "escape-time", "2000")
		defer wheelTmux(t, c, "set-option", "-s", "escape-time", shipped)
		for _, scrolled := range []bool{true, false} {
			if scrolled {
				wheelTmux(t, c, "copy-mode", "-t", "="+name+":")
			}
			before, _ := os.ReadFile(file)
			all := append([]byte(session.ScrollbackExit), text...)
			if _, err := term.Write(all[:1]); err != nil {
				t.Fatal(err)
			}
			time.Sleep(50 * time.Millisecond) // the gap is what is tested, not a wait
			if _, err := term.Write(all[1:]); err != nil {
				t.Fatal(err)
			}
			var got []byte
			waitFor(t, func() bool {
				now, _ := os.ReadFile(file)
				got = now[len(before):]
				return len(got) >= len(text)
			}, "split key: text reached the program")
			if !bytes.Equal(got, text) || inMode(t, c, name) {
				t.Fatalf("split key (scrolled back %v): program received %q, in a mode %v", scrolled, got, inMode(t, c, name))
			}
		}
	}

	wheelTmux(t, c, "copy-mode", "-t", "="+name+":")
	client := wheelTmux(t, c, "list-clients", "-F", "#{client_name}")
	wheelTmux(t, c, "switch-client", "-c", client, "-T", "prefix")
	typed("prefix pending")
}

func TestScrollbackExitLeavesCopyModeAndKeepsTheInput(t *testing.T) {
	ctx := context.Background()
	checkEscapeTime := func(t *testing.T, c *tmux.Client) {
		t.Helper()
		if got := wheelTmux(t, c, "show-options", "-sv", "escape-time"); got != "25" {
			t.Fatalf("escape-time = %s, want 25", got)
		}
	}

	t.Run("server started with the config", func(t *testing.T) {
		s := newService(t)
		c := s.Tmux
		c.Config = filepath.Join(t.TempDir(), "tmux.conf")
		if err := os.WriteFile(c.Config, []byte(session.TmuxConf), 0o600); err != nil {
			t.Fatal(err)
		}
		// The daemon may run KeepServer before any session exists.
		if err := s.KeepServer(ctx); err != nil {
			t.Fatal(err)
		}
		created := mustCreate(t, s, session.CreateOpts{})
		checkEscapeTime(t, c)
		attach, err := s.PhoneAttach(ctx, created.ID)
		if err != nil {
			t.Fatal(err)
		}
		version := wheelTmux(t, c, "display-message", "-p", "#{version}")
		if session.TmuxAtLeast(version, 3, 4) {
			if attach.ScrollbackExit != session.ScrollbackExit {
				t.Fatalf("first attach on tmux %s offers %q", version, attach.ScrollbackExit)
			}
			checkEscapeTime(t, c)
		}
		file := typedInto(t, c, "fresh")
		checkScrollExit(t, c, "fresh", file, attachTerminal(t, c, "fresh"))
	})

	t.Run("server started by an older helper", func(t *testing.T) {
		s := newService(t)
		file := typedInto(t, s.Tmux, "old")
		wheelTmux(t, s.Tmux, "set-option", "-s", "escape-time", "0")
		for range 2 {
			if err := s.KeepServer(ctx); err != nil {
				t.Fatal(err)
			}
		}
		checkEscapeTime(t, s.Tmux)
		checkScrollExit(t, s.Tmux, "old", file, attachTerminal(t, s.Tmux, "old"))
	})
}

func TestPhoneAttachOffersScrollbackExitOnlyWhenEveryBindingIsThere(t *testing.T) {
	ctx := context.Background()
	s := newService(t)
	got := mustCreate(t, s, session.CreateOpts{})

	// The server was started without the config, as by an older helper.
	a, err := s.PhoneAttach(ctx, got.ID)
	if err != nil {
		t.Fatal(err)
	}
	if a.ScrollbackExit != "" {
		t.Fatalf("offered %q on a server without the key", a.ScrollbackExit)
	}

	if err := s.KeepServer(ctx); err != nil {
		t.Fatal(err)
	}
	a, err = s.PhoneAttach(ctx, got.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !session.TmuxAtLeast(wheelTmux(t, s.Tmux, "display-message", "-p", "#{version}"), 3, 4) {
		if a.ScrollbackExit != "" {
			t.Fatalf("offered %q on a tmux older than 3.4", a.ScrollbackExit)
		}
		return
	}
	if a.ScrollbackExit != session.ScrollbackExit {
		t.Fatalf("ScrollbackExit = %q after KeepServer, want %q", a.ScrollbackExit, session.ScrollbackExit)
	}

	for _, table := range session.ScrollExitTables {
		wheelTmux(t, s.Tmux, "unbind-key", "-T", table, session.ScrollExitKey)
		a, err = s.PhoneAttach(ctx, got.ID)
		if err != nil {
			t.Fatal(err)
		}
		if a.ScrollbackExit != "" {
			t.Errorf("offered with the %s binding missing", table)
		}
		if err := s.KeepServer(ctx); err != nil {
			t.Fatal(err)
		}
	}

	wheelTmux(t, s.Tmux, "set-option", "-s", "user-keys[900]", "\x1b[7768~")
	if a, _ = s.PhoneAttach(ctx, got.ID); a.ScrollbackExit != "" {
		t.Error("offered while the key is set to another sequence")
	}
	wheelTmux(t, s.Tmux, "set-option", "-s", "user-keys[900]", `\033[7767~`)
	if a, _ = s.PhoneAttach(ctx, got.ID); a.ScrollbackExit != "" {
		t.Error("offered while the key is set to literal backslash text")
	}
}

func TestTmuxAtLeast(t *testing.T) {
	for v, want := range map[string]bool{
		"3.4": true, "3.6a": true, "next-3.7": true, "4.0": true,
		"3.3a": false, "3.2": false, "2.9": false, "": false, "master": false,
	} {
		if got := session.TmuxAtLeast(v, 3, 4); got != want {
			t.Errorf("TmuxAtLeast(%q, 3, 4) = %v, want %v", v, got, want)
		}
	}
}
