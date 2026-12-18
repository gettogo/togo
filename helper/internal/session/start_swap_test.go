package session_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/panelock"
	"github.com/gettogo/togo/helper/internal/session"
	"github.com/gettogo/togo/helper/internal/starts"
	"github.com/gettogo/togo/helper/internal/wire"
)

// A start of a session id must not be replaced between an operation's
// look at the session and its act. Each test below ends the tmux server
// at that moment and restores the id, so a second start exists under the
// same name, then lets the operation go on: it must fail on the start it
// looked at, never act on the new one.

type restoreResult struct {
	sess session.Session
	err  error
}

// restoreBetween returns swap, which ends s's tmux server and restores id
// in the background, returning once the restore has finished or waits for
// the pane, and done, which waits for the restore and returns its session.
func restoreBetween(t *testing.T, s *session.Service, id string) (swap func(), done func() session.Session) {
	t.Helper()
	var res chan restoreResult
	var finished *restoreResult
	swap = func() {
		res = make(chan restoreResult, 1)
		killServer(t, s)
		if len(mustRestorable(t, s)) != 1 {
			t.Fatal("the session is not restorable")
		}
		go func() {
			b, err := s.Restore(context.Background(), id, false)
			res <- restoreResult{b, err}
		}()
		for deadline := time.Now().Add(10 * time.Second); ; {
			select {
			case r := <-res:
				finished = &r
				return
			default:
			}
			if panelock.Waiting(id) {
				return
			}
			if time.Now().After(deadline) {
				t.Fatal("the restore neither finished nor waited for the pane")
			}
			time.Sleep(time.Millisecond)
		}
	}
	done = func() session.Session {
		t.Helper()
		if res == nil {
			t.Fatal("the operation returned before checking the start to replace")
		}
		r := finished
		if r == nil {
			select {
			case got := <-res:
				r = &got
			case <-time.After(10 * time.Second):
				t.Fatal("the restore never finished after the operation returned")
			}
		}
		if r.err != nil {
			t.Fatalf("Restore: %v", r.err)
		}
		return r.sess
	}
	return swap, done
}

// The reply was approved for the first start: a start made after the look
// gets none of it, and the send reports that it failed.
func TestAReplyCheckedForOneStartNeverReachesTheNext(t *testing.T) {
	s := replyService(t)
	s.Starts = starts.New()
	a, out := teeSession(t, s)
	swap, done := restoreBetween(t, s, a.ID)
	err := s.SendTextSeen(context.Background(), a.ID, "only for the first start", true,
		func(cur session.Session) (string, *wire.SessionExit, bool) {
			if cur.Run != a.Run {
				t.Fatalf("looked at start %d, want %d", cur.Run, a.Run)
			}
			swap()
			return "idle", nil, true
		})
	b := done()
	if b.Run <= a.Run {
		t.Fatalf("restored start %d, want after %d", b.Run, a.Run)
	}
	if err == nil {
		t.Fatal("the reply checked for the first start was sent to the next")
	}
	waitPane(t, s, b.ID, "tee")
	if body, _ := os.ReadFile(out); strings.Contains(string(body), "only for the first start") {
		t.Fatal("the next start received the reply")
	}
}

// onceThenTee writes an agent that exits the first time it runs and copies
// its input from then on, and returns its path.
func onceThenTee(t *testing.T, dir string) string {
	t.Helper()
	p := filepath.Join(dir, "agent")
	script := "#!/bin/sh\nd=$(dirname \"$0\")\nif [ -f \"$d/runs\" ]; then exec /usr/bin/tee -a \"$d/in\"; fi\necho first > \"$d/runs\"\n"
	if err := os.WriteFile(p, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

// A relaunch of a start whose agent was gone does not kill the agent of a
// start made after it looked.
func TestARelaunchCheckedForOneStartNeverReplacesTheNext(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	s := newService(t)
	dir := realpath(t, t.TempDir())
	a := mustCreate(t, s, session.CreateOpts{Agent: wire.AgentCustom, Program: onceThenTee(t, dir), Cwd: dir})
	// Before the agent starts, the wrapper alone also looks like an
	// agent that has exited. Wait for the first invocation to run.
	waitRuns(t, dir, 1)
	waitAgent(t, s, a.ID, true)
	swap, done := restoreBetween(t, s, a.ID)
	session.OnChecked(s, func(op string) {
		if op == "relaunch" {
			swap()
		}
	})
	_, err := s.Relaunch(context.Background(), a.ID, nil)
	session.OnChecked(s, nil)
	done()
	if err == nil {
		t.Fatal("the relaunch checked for the first start replaced the next")
	}
}

// A harness relaunch of one start does not restart a start made after it
// looked, nor one made before it was asked.
func TestAHarnessRelaunchOfOneStartNeverReplacesAnother(t *testing.T) {
	s := replyService(t)
	a, out := teeSession(t, s)
	argv := []string{"/usr/bin/tee", out}
	swap, done := restoreBetween(t, s, a.ID)
	session.OnChecked(s, func(op string) {
		if op == "relaunchWith" {
			swap()
		}
	})
	err := s.RelaunchWith(context.Background(), a.ID, a.Run, argv, nil, nil)
	session.OnChecked(s, nil)
	b := done()
	if err == nil {
		t.Fatal("the relaunch asked for the first start replaced the next")
	}
	waitPane(t, s, b.ID, "tee")
	if err := s.RelaunchWith(context.Background(), a.ID, a.Run, argv, nil, nil); err == nil {
		t.Fatalf("a relaunch of start %d restarted start %d", a.Run, b.Run)
	}
}

// recorded returns id's session record.
func recorded(t *testing.T, s *session.Service, id string) session.ManifestEntry {
	t.Helper()
	entries, err := s.Manifest.All()
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.ID == id {
			return e
		}
	}
	t.Fatalf("no record of %s", id)
	return session.ManifestEntry{}
}

// A mute reports the session it muted, and the record a restore reads
// says what the session's own option says.
func TestAMuteNeverSplitsAcrossTwoStarts(t *testing.T) {
	s := newService(t)
	a := mustCreate(t, s, session.CreateOpts{})
	swap, done := restoreBetween(t, s, a.ID)
	session.OnChecked(s, func(op string) {
		if op == "mute" {
			swap()
		}
	})
	got, err := s.SetMuted(context.Background(), a.ID, true)
	session.OnChecked(s, nil)
	b := done()
	if err == nil && (!got.Muted || got.Run != b.Run) {
		t.Fatalf("SetMuted reported start %d muted=%v, the mute went to start %d", got.Run, got.Muted, a.Run)
	}
	cur, err := s.Resolve(context.Background(), a.ID)
	if err != nil {
		t.Fatal(err)
	}
	if rec := recorded(t, s, a.ID); rec.Muted != cur.Muted {
		t.Fatalf("the record says muted=%v, start %d says %v", rec.Muted, cur.Run, cur.Muted)
	}
}

// A rename reports the session it renamed, and the record a restore reads
// says what the session's own option says.
func TestARenameNeverSplitsAcrossTwoStarts(t *testing.T) {
	s := newService(t)
	a := mustCreate(t, s, session.CreateOpts{})
	swap, done := restoreBetween(t, s, a.ID)
	session.OnChecked(s, func(op string) {
		if op == "rename" {
			swap()
		}
	})
	got, err := s.Rename(context.Background(), a.ID, "api server")
	session.OnChecked(s, nil)
	b := done()
	if err == nil && (got.Name != "api server" || got.Run != b.Run) {
		t.Fatalf("Rename reported start %d named %q, the name went to start %d", got.Run, got.Name, a.Run)
	}
	cur, err := s.Resolve(context.Background(), a.ID)
	if err != nil {
		t.Fatal(err)
	}
	if rec := recorded(t, s, a.ID); rec.Name != cur.Name {
		t.Fatalf("the record says %q, start %d says %q", rec.Name, cur.Run, cur.Name)
	}
}
