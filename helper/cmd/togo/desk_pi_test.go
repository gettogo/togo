package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// Two Pi started with `togo new` in one folder, the first left idle: each
// is started on a file of its own, so the second's chat is read although
// the first could have written any file of the folder.
func TestTwoDeskPisInOneFolder(t *testing.T) {
	home := piHome(t)
	runWorkspaceDaemon(t, home, false)
	dir := filepath.Join(os.Getenv("HOME"), "proj")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	// The stand-in Pi as the real one: no file before the first prompt,
	// closed between entries.
	if err := os.WriteFile(filepath.Join(dir, ".pi-test"), []byte("real"), 0o600); err != nil {
		t.Fatal(err)
	}
	v1 := legacyClient(t, home)
	var ids []string
	for range 2 {
		if code, _, stderr := runCLI(t, nil, "new", "pi", "--dir", dir, "--detach"); code != 0 {
			t.Fatalf("togo new pi: %d %s", code, stderr)
		}
		var listed struct {
			Sessions []struct {
				ID    string `json:"id"`
				Agent string `json:"agent"`
			} `json:"sessions"`
		}
		v1.must("session.list", map[string]any{}, &listed)
		for _, s := range listed.Sessions {
			if s.Agent == "pi" && !slices.Contains(ids, s.ID) {
				ids = append(ids, s.ID)
			}
		}
	}
	if len(ids) != 2 {
		t.Fatalf("sessions %v", ids)
	}
	second := ids[1]
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		out, _ := exec.Command("tmux", "-L", os.Getenv("TOGO_TMUX_LABEL"), "capture-pane", "-p", "-t", "="+second+":").Output()
		if strings.Contains(string(out), "────") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the second Pi never drew its terminal")
		}
	}
	typeInto(t, second, "secondwords")
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(100 * time.Millisecond) {
		if slices.ContainsFunc(chatTexts(v1, second), func(s string) bool { return strings.Contains(s, "secondwords") }) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the second Pi's chat was never read")
		}
	}
	if got := chatTexts(v1, ids[0]); len(got) != 0 {
		t.Fatalf("the idle Pi shows %q", got)
	}
}
