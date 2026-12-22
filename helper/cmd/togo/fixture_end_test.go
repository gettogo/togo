package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness/procs"
)

// The helper's tap of a pane writes its counter under the home until just
// after the tmux server has ended: the home is removed only after it.
func TestFixtureWaitsForThePaneTap(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux not on PATH")
	}
	ended := filepath.Join(t.TempDir(), "ended")
	t.Run("fixture", func(t *testing.T) {
		dir := fixtureDir(t)
		socks := filepath.Join(dir, "tmux-"+strconv.Itoa(os.Getuid()))
		if err := os.Mkdir(socks, 0o700); err != nil {
			t.Fatal(err)
		}
		tmux := func(args ...string) {
			if out, err := exec.Command("tmux", append([]string{"-S", filepath.Join(socks, "s")}, args...)...).CombinedOutput(); err != nil {
				t.Fatalf("tmux %v: %v %s", args, err, out)
			}
		}
		tmux("new-session", "-d", "-s", "s", "sleep 60")
		tmux("pipe-pane", "-t", "s", "echo > '"+dir+"/tap'; cat > /dev/null; sleep 0.5; echo > '"+ended+"'")
		for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
			if _, err := os.Stat(filepath.Join(dir, "tap")); err == nil {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("the pipe program never started")
			}
		}
	})
	if _, err := os.Stat(ended); err != nil {
		t.Fatalf("the home was removed before the pipe program ended: %v", err)
	}
}

// An agent's server may take its time over SIGTERM: the helper kills it
// only after eight seconds, so one that ends after three is not a leak.
func TestFixtureWaitsOutASlowAgentServer(t *testing.T) {
	cmd := exec.Command("sleep", "3")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go func() { _ = cmd.Wait() }()
	birth, err := procs.Birth(cmd.Process.Pid)
	if err != nil {
		t.Fatal(err)
	}
	if !(fixtureProcess{cmd.Process.Pid, birth}).stopped(t) {
		t.Fatal("given up on before the helper would have killed it")
	}
}
