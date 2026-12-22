package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
	"time"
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
