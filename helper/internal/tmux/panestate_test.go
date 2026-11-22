package tmux_test

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/tmux"
	"github.com/gettogo/togo/helper/internal/tmux/tmuxtest"
)

func TestPaneStateMissingSession(t *testing.T) {
	c := tmuxtest.New(t)
	rawSink(t, c, "s_abcdefghij")
	if _, err := c.PaneState(context.Background(), "=s_zzzzzzzzzz:"); !errors.Is(err, tmux.ErrNoSession) {
		t.Fatalf("PaneState of a missing session = %v, want ErrNoSession", err)
	}
}

// attachTerminal attaches a terminal client to the session, as the phone
// does, and returns the writer of what that terminal types. script(1)
// provides the terminal.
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
		st, err := c.PaneState(context.Background(), "="+name+":")
		return err == nil && strings.HasSuffix(st.Geometry, "/1")
	})
	return in
}

// Keys typed in an attached terminal move the input time the watcher
// reads; output the pane draws does not.
func TestPaneStateInputFollowsKeysNotOutput(t *testing.T) {
	c := tmuxtest.New(t)
	ctx := context.Background()
	const name = "s_abcdefghij"
	if err := c.NewSession(ctx, tmux.NewSessionOpts{Name: name, Dir: t.TempDir(),
		Command: []string{"sh", "-c", "while :; do date; sleep 0.2; done"}}); err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	if st, err := c.PaneState(ctx, "="+name+":"); err != nil || !strings.Contains(st.Geometry, "x") || !strings.HasSuffix(st.Geometry, "/0") {
		t.Fatalf("PaneState = %+v, %v, want WxH/0", st, err)
	}
	term := attachTerminal(t, c, name)
	attached, err := c.PaneState(ctx, "="+name+":")
	if err != nil || attached.Input.IsZero() {
		t.Fatalf("PaneState after attach = %+v, %v, want an input time", attached, err)
	}
	// The pane draws a line every 200 ms; the stamp holds for over two
	// whole seconds.
	time.Sleep(2200 * time.Millisecond) // the absence of a change is what is tested
	if st, _ := c.PaneState(ctx, "="+name+":"); !st.Input.Equal(attached.Input) {
		t.Fatalf("input time moved from %v to %v with output only", attached.Input, st.Input)
	}
	if _, err := term.Write([]byte("x")); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool {
		st, _ := c.PaneState(ctx, "="+name+":")
		return st.Input.After(attached.Input)
	})
}
