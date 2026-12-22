package session_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/session"
)

// Where an agent's records are looked for: the start folder A stands in
// only for a current folder that is empty, or that is the tmux server's own
// while the session starts. A readable folder B always wins. A's name holds
// the separator of a listing.
func TestRecordsDir(t *testing.T) {
	s := newService(t)
	root := realpath(t, t.TempDir())
	a, b, own := filepath.Join(root, "a|~F~|x y"), filepath.Join(root, "b"), filepath.Join(root, "server")
	for _, d := range []string{a, b, own} {
		if err := os.Mkdir(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(session.SetServerFolder(func(_ context.Context, pid int) (string, error) {
		if pid <= 0 {
			t.Errorf("server pid %d", pid)
		}
		return own, nil
	}))
	created := mustCreate(t, s, session.CreateOpts{Agent: "shell", Cwd: a})
	for _, c := range []struct {
		name, cwd string
		age       time.Duration
		managed   bool
		want      string
	}{
		{"not read yet", "", 0, true, a},
		{"not read later", "", time.Hour, true, a},
		{"the server's folder at the start", own, time.Second, true, a},
		{"the server's folder later", own, time.Hour, true, ""},
		{"moved at once", b, 0, true, ""},
		{"moved later", b, time.Hour, true, ""},
		{"still where it started", a, 0, true, ""},
		{"someone else's session", "", 0, false, ""},
	} {
		sess := session.Session{ID: created.ID, Cwd: c.cwd, Managed: c.managed, CreatedAt: fixedNow.Add(-c.age)}
		if got := s.RecordsDir(context.Background(), sess); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}

	// Moved to a folder with a plain name, the session is listed there,
	// whatever the one it started in is called.
	tmuxOut(t, s.Tmux, "respawn-pane", "-k", "-t", "="+created.ID+":", "-c", a, "/bin/sh", "-c", "cd '"+b+"' && exec sleep 600")
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if list := mustList(t, s); len(list) == 1 && list[0].Cwd == b {
			return
		}
		if time.Now().After(end) {
			t.Fatalf("not listed in B: %+v", mustList(t, s))
		}
	}
}
