package session

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestNewPiFile(t *testing.T) {
	t.Setenv("PI_CODING_AGENT_SESSION_DIR", "")
	t.Setenv("PI_CODING_AGENT_DIR", "")
	home := t.TempDir()
	s := &Service{Home: home}
	original := Launch{Program: "pi", Args: []string{"--model", "local"}}
	check := func(agent string, l Launch) {
		t.Helper()
		if got, path := s.newPiFile(agent, home, l); path != "" || !slices.Equal(got.Argv(), l.Argv()) {
			t.Fatalf("unexpected change for %s %v", agent, l.Args)
		}
	}
	check("pi", original)
	s.EnablePiLaunchFiles()
	check("custom", original)
	for _, flag := range []string{"--session", "--session-dir", "--continue", "--resume", "-r", "-c", "--no-session", "--fork"} {
		check("pi", Launch{Program: "pi", Args: []string{flag, "other"}})
	}
	run, path := s.newPiFile("pi", home, original)
	_, other := s.newPiFile("pi", home, original)
	cwd, _ := filepath.EvalSymlinks(home)
	folder := filepath.Join(home, ".pi", "agent", "sessions", "-"+strings.ReplaceAll(cwd, "/", "-")+"--")
	if path == other || filepath.Dir(path) != folder || !strings.HasSuffix(path, ".jsonl") || !slices.Equal(run.Args, []string{"--model", "local", "--session", path}) {
		t.Fatal("missing distinct Pi session paths")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("file must be absent before Pi starts")
	}
	t.Setenv("PI_CODING_AGENT_SESSION_DIR", home)
	check("pi", original)
}
