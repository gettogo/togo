package session

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// Every fresh Pi gets its file named, whoever starts it; the person's own
// choice of session, a subcommand, and a moved session folder are left
// alone.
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
	check("custom", original)
	for _, args := range [][]string{
		{"--session", "other"}, {"--session=other"}, {"--session-dir", "d"}, {"--continue"}, {"-c"},
		{"--resume"}, {"-r"}, {"--no-session"}, {"--fork", "x"}, {"--print", "hi"}, {"-p", "hi"},
		{"--mode", "rpc"}, {"--export", "f"}, {"--list-models"}, {"--help"}, {"-h"}, {"--version"}, {"-v"},
		{"install", "x"}, {"update"}, {"list"}, {"config"}, {"--", "--session"},
	} {
		check("pi", Launch{Program: "pi", Args: args})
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
	if run, path := s.newPiFile("pi", home, Launch{Program: "pi", Args: []string{"fix the tests"}}); path == "" || run.Args[0] != "fix the tests" {
		t.Fatal("a Pi started with a message gets no file")
	}
	check("pi", Launch{Program: "pi", Env: map[string]string{"PI_CODING_AGENT_DIR": "/elsewhere"}})
	t.Setenv("PI_CODING_AGENT_SESSION_DIR", home)
	check("pi", original)
	t.Setenv("PI_CODING_AGENT_SESSION_DIR", "")
	t.Setenv("PI_CODING_AGENT_DIR", home)
	check("pi", original)
}

// A Pi restored to its conversation is started on the file the session
// followed, not on the newest one of the folder.
func TestRestorePiOnItsFile(t *testing.T) {
	t.Setenv("PI_CODING_AGENT_SESSION_DIR", "")
	t.Setenv("PI_CODING_AGENT_DIR", "")
	home := t.TempDir()
	togo := t.TempDir()
	s := &Service{Home: home, Manifest: &Manifest{Path: filepath.Join(togo, "sessions.json")}}
	file := filepath.Join(home, ".pi", "agent", "sessions", "--x--", "a.jsonl")
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(togo, "run"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(togo, "run", "follow-s_pirestore1.json"), []byte(`{"path":"`+file+`","proven":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	e := ManifestEntry{ID: "s_pirestore1", Agent: "pi"}
	real, _ := filepath.EvalSymlinks(file)
	if got := s.knownPiFile(e); got != file && got != real {
		t.Fatalf("known file %q, want %q", got, file)
	}
	if got := s.knownPiFile(ManifestEntry{ID: "s_pirestore2", Agent: "pi"}); got != "" {
		t.Fatalf("a session with no record knows %q", got)
	}
	if got := s.knownPiFile(ManifestEntry{ID: "s_pirestore1", Agent: "omp"}); got != "" {
		t.Fatalf("another agent knows %q", got)
	}
}
