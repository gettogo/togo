package procs

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

// Of the agents ps lists, a neighbour is one of this user that is
// no zombie and not in the session's tree: another user's agent cannot
// write this user's records. macOS and procps print the same columns.
func TestNeighboursSkipOtherUsersAndZombies(t *testing.T) {
	me := os.Getuid()
	other := me + 1
	if other == 0 {
		other = 2
	}
	for name, out := range map[string]string{
		"macos": fmt.Sprintf(`  10   %d S+   /opt/homebrew/bin/kimi --yolo
  11   %d Ss   kimi
  12     0 S    /usr/local/bin/kimi
  13   %d Z    kimi
  14   %d S+   /bin/zsh
  15   %d S    kimi
`, me, other, me, me, me),
		"linux": fmt.Sprintf(`     10  %d Sl+  /home/a/.local/bin/kimi --yolo
     11  %d Sl   kimi
     12     0 S    kimi
     13  %d Z+   [kimi] <defunct>
     14  %d Ss   -bash
     15  %d S    python3 -m kimi
`, me, other, me, me, me),
	} {
		procs := parsePSUser(out)
		if len(procs) != 6 {
			t.Fatalf("%s: parsed %d lines", name, len(procs))
		}
		got := neighbours(procs, []string{"kimi"}, map[int]bool{15: true})
		mine := []int{10}
		if me == 0 {
			mine = []int{10, 12}
		}
		if !slices.Equal(got, mine) {
			t.Errorf("%s: neighbours %v, want %v", name, got, mine)
		}
		// Without the columns (BusyBox) every one counts but procps's
		// zombie, whose name ps shows in brackets.
		want := map[string][]int{"macos": {10, 11, 12, 13, 15}, "linux": {10, 11, 12, 15}}[name]
		for i := range procs {
			procs[i].uid, procs[i].stat = -1, ""
		}
		if got := neighbours(procs, []string{"kimi"}, nil); !slices.Equal(got, want) {
			t.Errorf("%s: without users %v", name, got)
		}
	}
}

// lsof is found outside a short PATH: macOS keeps it in /usr/sbin.
func TestToolOutsideThePath(t *testing.T) {
	t.Setenv("PATH", "/nonexistent")
	if p := tool("ls"); p != "/bin/ls" && p != "/usr/bin/ls" {
		t.Fatalf("tool(ls) = %q", p)
	}
	if tool("no-such-tool-here") != "no-such-tool-here" {
		t.Fatal("a missing tool is not left to fail by name")
	}
}

// An agent of this user in another folder is no neighbour, also with a
// PATH that lacks the folder lsof lives in (the helper's tests run so).
func TestOthersWithAShortPath(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "fakeagent")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\nsleep 30\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(bin)
	cmd.Dir = dir
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	pane := exec.Command("sleep", "30")
	if err := pane.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = pane.Process.Kill(); _ = pane.Wait() }()
	time.Sleep(200 * time.Millisecond)
	t.Setenv("PATH", "/usr/bin:/bin")
	s := Session{Panes: func(context.Context) ([]int, error) { return []int{pane.Process.Pid}, nil }}
	if got, err := s.Others(context.Background(), []string{"fakeagent"}, t.TempDir()); err != nil || got {
		t.Fatalf("an agent in another folder: %v %v", got, err)
	}
	if got, err := s.Others(context.Background(), []string{"fakeagent"}, dir); err != nil || !got {
		t.Fatalf("an agent in this folder: %v %v", got, err)
	}
}
