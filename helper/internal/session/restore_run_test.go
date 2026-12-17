package session_test

import (
	"context"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/session"
)

// runs reads the session's count of starts as the list, Resolve and the
// record have it.
func runs(t *testing.T, s *session.Service, id string) (listed, recorded int) {
	t.Helper()
	got, err := s.Resolve(context.Background(), id)
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	all, err := s.Manifest.All()
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range all {
		if e.ID == id {
			recorded = e.Run
		}
	}
	return got.Run, recorded
}

// The count of starts of a session id only goes up: 1 at create, one
// more at each restore, whatever the clock reads (set back an hour, or
// the same second as before), and across a helper restart, which keeps
// it in the record and on the tmux session.
func TestRestoreRaisesTheCountOfStarts(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	s := newService(t)
	created := mustCreate(t, s, session.CreateOpts{})
	if l, r := runs(t, s, created.ID); created.Run != 1 || l != 1 || r != 1 {
		t.Fatalf("created: run %d, listed %d, recorded %d; want 1", created.Run, l, r)
	}
	restore := func(s *session.Service, want int) {
		t.Helper()
		killServer(t, s)
		got, err := s.Restore(context.Background(), created.ID, false)
		if err != nil {
			t.Fatal(err)
		}
		if l, r := runs(t, s, created.ID); got.Run != want || l != want || r != want {
			t.Fatalf("restored: run %d, listed %d, recorded %d; want %d", got.Run, l, r, want)
		}
	}
	s.Now = func() time.Time { return fixedNow.Add(-time.Hour) } // the clock set back
	restore(s, 2)
	restore(s, 3) // in the same second
	// The helper started again on the same record and server.
	again := &session.Service{Tmux: s.Tmux, Recent: s.Recent, LockFile: s.LockFile, Shell: s.Shell,
		Manifest: &session.Manifest{Path: s.Manifest.Path}, Now: func() time.Time { return fixedNow.Add(-2 * time.Hour) }}
	restore(again, 4)
}

// A session an earlier helper started has no count: it is 0, and its
// first restore makes it 1.
func TestRestoreOfASessionFromAnEarlierHelper(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	s := newService(t)
	created := mustCreate(t, s, session.CreateOpts{})
	tmuxOut(t, s.Tmux, "set-option", "-u", "-t", created.ID, "@togo_run")
	all, err := s.Manifest.All()
	if err != nil || len(all) != 1 {
		t.Fatalf("record %+v %v", all, err)
	}
	old := all[0]
	old.Run = 0
	if err := s.Manifest.Put(old); err != nil {
		t.Fatal(err)
	}
	if l, _ := runs(t, s, created.ID); l != 0 {
		t.Fatalf("an earlier helper's session listed with run %d, want 0", l)
	}
	killServer(t, s)
	got, err := s.Restore(context.Background(), created.ID, false)
	if err != nil {
		t.Fatal(err)
	}
	if l, r := runs(t, s, created.ID); got.Run != 1 || l != 1 || r != 1 {
		t.Fatalf("restored: run %d, listed %d, recorded %d; want 1", got.Run, l, r)
	}
}
