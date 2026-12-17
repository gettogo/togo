package session_test

import (
	"context"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/session"
	"github.com/gettogo/togo/helper/internal/starts"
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

// Start 2 fails while tmux is asked to create it, its outcome unknown.
// Its number stays used: after a helper restart the next restore gets 3,
// which lives, and the failed 2 is dead.
func TestAFailedStartKeepsItsNumber(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	s := newService(t)
	s.Starts = starts.New()
	created := mustCreate(t, s, session.CreateOpts{})
	killServer(t, s)
	ctx, cancel := context.WithCancel(context.Background())
	s.PrepareLaunch = func(_ context.Context, _, _ string, l session.Launch) (session.Launch, error) {
		cancel() // the tmux call that follows cannot finish
		return l, nil
	}
	if _, err := s.Restore(ctx, created.ID, false); err == nil {
		t.Fatal("the restore went through")
	}
	// Not made: the next listing misses it and ends it, unannounced.
	if n, ended, shown := s.Starts.Gone(created.ID, s.Starts.Mark()); !ended || n != 2 || shown {
		t.Fatalf("the failed start 2: %d ended %v shown %v", n, ended, shown)
	}
	again := &session.Service{Tmux: s.Tmux, Recent: s.Recent, LockFile: s.LockFile, Shell: s.Shell,
		Manifest: &session.Manifest{Path: s.Manifest.Path}, Now: s.Now, Starts: starts.New()}
	got, err := again.Restore(context.Background(), created.ID, false)
	if err != nil {
		t.Fatal(err)
	}
	if n, live := again.Starts.Current(created.ID); got.Run != 3 || n != 3 || !live {
		t.Fatalf("the retry: run %d, registry %d live %v; want 3, live", got.Run, n, live)
	}
}
