package session_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/session"
)

// After the tmux server is gone, a Pi restored with resume goes back to
// the conversation the session followed, not a newer neighbour's; one
// restored without resume starts a file of its own, and nothing the former
// process was followed on is left to be taken for it.
func TestRestorePiAfterTmuxLost(t *testing.T) {
	t.Setenv("PI_CODING_AGENT_SESSION_DIR", "")
	t.Setenv("PI_CODING_AGENT_DIR", "")
	s := newService(t)
	s.Home = realpath(t, t.TempDir())
	dir := realpath(t, t.TempDir())
	recorder(t, s, dir, "pi")
	s.Path += string(filepath.ListSeparator) + "/usr/bin:/bin"
	c := mustCreate(t, s, session.CreateOpts{Agent: "pi", Cwd: dir})
	waitRuns(t, dir, 1)
	own := s.PiLaunchFile(c.ID)
	if own == "" {
		t.Fatal("no launch file")
	}
	write := func(p, body string, at time.Time) {
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, at, at); err != nil {
			t.Fatal(err)
		}
	}
	old := time.Now().Add(-2 * time.Hour)
	write(own, "{}\n", old)
	write(filepath.Join(filepath.Dir(own), "2099-01-01T00-00-00-000Z_neighbour.jsonl"), "{}\n", time.Now())
	record := filepath.Join(filepath.Dir(s.Manifest.Path), "run", "follow-"+c.ID+".json")
	write(record, `{"path":"`+own+`","proven":true}`, old)

	killServer(t, s)
	if _, err := s.Restore(context.Background(), c.ID, true); err != nil {
		t.Fatal(err)
	}
	if run := waitRuns(t, dir, 2)[1]; run != "--session "+own {
		t.Fatalf("resumed run %q, want it on %s", run, own)
	}
	if _, err := os.Stat(record); err != nil {
		t.Fatalf("the record of a resumed session: %v", err)
	}

	killServer(t, s)
	if _, err := s.Restore(context.Background(), c.ID, false); err != nil {
		t.Fatal(err)
	}
	run := waitRuns(t, dir, 3)[2]
	if !strings.HasPrefix(run, "--session ") || strings.Contains(run, own) || strings.Contains(run, "neighbour") {
		t.Fatalf("fresh run %q, want a file of its own", run)
	}
	if _, err := os.Stat(record); !os.IsNotExist(err) {
		t.Fatalf("the former process's record outlived a fresh restore: %v", err)
	}
}

// A fresh restore that could not start leaves the conversation the
// session followed for a retry with resume, and so does one the helper
// was killed in the middle of.
func TestRestorePiKeepsItsRecordUntilAFreshStartRuns(t *testing.T) {
	t.Setenv("PI_CODING_AGENT_SESSION_DIR", "")
	t.Setenv("PI_CODING_AGENT_DIR", "")
	s := newService(t)
	s.Home = realpath(t, t.TempDir())
	dir := realpath(t, t.TempDir())
	recorder(t, s, dir, "pi")
	s.Path += string(filepath.ListSeparator) + "/usr/bin:/bin"
	c := mustCreate(t, s, session.CreateOpts{Agent: "pi", Cwd: dir})
	waitRuns(t, dir, 1)
	own := s.PiLaunchFile(c.ID)
	if err := os.MkdirAll(filepath.Dir(own), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(own, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	record := filepath.Join(filepath.Dir(s.Manifest.Path), "run", "follow-"+c.ID+".json")
	if err := os.MkdirAll(filepath.Dir(record), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(record, []byte(`{"path":"`+own+`","proven":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	killServer(t, s)
	// tmux refuses to start the session.
	real := s.Tmux.Bin
	wrap := filepath.Join(t.TempDir(), "tmux")
	script := "#!/bin/sh\nfor a; do [ \"$a\" = new-session ] && exit 1; done\nexec '" + real + "' \"$@\"\n"
	if err := os.WriteFile(wrap, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	s.Tmux.Bin = wrap
	if _, err := s.Restore(context.Background(), c.ID, false); err == nil {
		t.Fatal("the fresh restore started")
	}
	s.Tmux.Bin = real
	if _, err := os.Stat(record); err != nil {
		t.Fatalf("a fresh restore that did not start lost the record: %v", err)
	}
	// A helper killed between moving the record aside and the start.
	if err := os.Rename(record, record+".aside"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Restore(context.Background(), c.ID, true); err != nil {
		t.Fatal(err)
	}
	if run := waitRuns(t, dir, 2)[1]; run != "--session "+own {
		t.Fatalf("the retry with resume ran %q, want it on %s", run, own)
	}
}
