package tmuxtest_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/tmux"
	"github.com/gettogo/togo/helper/internal/tmux/tmuxtest"
)

func TestCleanupRemovesSocketFile(t *testing.T) {
	var socket string
	t.Run("server", func(t *testing.T) {
		c := tmuxtest.New(t)
		if err := c.NewSession(context.Background(), tmux.NewSessionOpts{Name: "s", Dir: t.TempDir()}); err != nil {
			t.Fatalf("NewSession: %v", err)
		}
		socket = tmuxtest.SocketPath(c.Socket[1])
		if tmuxtest.StaleSocket(socket) {
			t.Fatal("running tmux was mistaken for a stale socket")
		}
		if _, err := os.Stat(socket); err != nil {
			t.Fatalf("socket %s missing while the server runs: %v", socket, err)
		}
	})
	if !tmuxtest.StaleSocket(socket) {
		t.Error("missing socket counted as live")
	}
	if _, err := os.Stat(socket); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("socket %s still present after cleanup (err %v)", socket, err)
	}
}

// The program a pane's output is piped to is the server's child, not the
// pane's, and goes on after the server ends: cleanup waits for it, or it
// writes into the test's folder while that is removed.
func TestCleanupWaitsForThePipeProgram(t *testing.T) {
	mark := filepath.Join(t.TempDir(), "ended")
	t.Run("server", func(t *testing.T) {
		c := tmuxtest.New(t)
		if err := c.NewSession(context.Background(), tmux.NewSessionOpts{Name: "s", Dir: t.TempDir()}); err != nil {
			t.Fatalf("NewSession: %v", err)
		}
		cmd := "echo > '" + mark + ".ready'; cat > /dev/null; sleep 0.5; echo > '" + mark + "'"
		if err := c.PipePane(context.Background(), "=s:", cmd); err != nil {
			t.Fatal(err)
		}
		for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
			if _, err := os.Stat(mark + ".ready"); err == nil {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("the pipe program never started")
			}
		}
	})
	if _, err := os.Stat(mark); err != nil {
		t.Fatalf("cleanup returned before the pipe program ended: %v", err)
	}
}
