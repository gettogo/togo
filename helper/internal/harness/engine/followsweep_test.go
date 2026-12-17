package engine

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/source"
	"github.com/gettogo/togo/helper/internal/session"
)

// A session removed while the helper was down leaves its follow files:
// the next start removes them. A live session's are kept, and so are
// ones written just now for a session the list does not name yet.
func TestSweepFollowsRemovesUnknownSessions(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	save := func(id string, age time.Duration) {
		env := harness.Env{SessionID: id, Vars: map[string]string{source.VarTogoHome: home}}
		source.SaveFollowed(env, "claude", "/p.jsonl")
		p := filepath.Join(home, "run", "follow-"+id+".claude.json")
		at := time.Now().Add(-age)
		if err := os.Chtimes(p, at, at); err != nil {
			t.Fatal(err)
		}
	}
	save("s_livelive01", time.Hour)
	save("s_gonegone01", time.Hour)
	save("s_newnewn01", 0)
	sweepFollows(context.Background(), fakeSessions{"s_livelive01": session.Session{ID: "s_livelive01"}}, home, time.Now)
	got := source.FollowSessions(home)
	if _, ok := got["s_gonegone01"]; ok || len(got) != 2 {
		t.Fatalf("after the sweep: %v", got)
	}
}

// restorableSessions is a session list that also knows which sessions a
// restart ended.
type restorableSessions struct {
	fakeSessions
	ended []string
	err   error
}

func (r restorableSessions) CanRestore(_ context.Context, id string) (bool, error) {
	return slices.Contains(r.ended, id), r.err
}

func saveOld(t *testing.T, home, id string) {
	t.Helper()
	source.SaveFollowed(harness.Env{SessionID: id, Vars: map[string]string{source.VarTogoHome: home}}, "claude", "/p.jsonl")
	p := filepath.Join(home, "run", "follow-"+id+".claude.json")
	at := time.Now().Add(-time.Hour)
	if err := os.Chtimes(p, at, at); err != nil {
		t.Fatal(err)
	}
}

// A session a reboot ended keeps what it followed while it can be
// restored: a restore goes back to that conversation. A list of them that
// cannot be read keeps everything.
func TestSweepFollowsKeepsRestorableSessions(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	saveOld(t, home, "s_endedend01")
	saveOld(t, home, "s_gonegone02")
	sweepFollows(context.Background(), restorableSessions{fakeSessions{}, []string{"s_endedend01"}, errors.New("tmux")}, home, time.Now)
	if got := source.FollowSessions(home); len(got) != 2 {
		t.Fatalf("an unreadable list swept: %v", got)
	}
	sweepFollows(context.Background(), restorableSessions{fakeSessions{}, []string{"s_endedend01"}, nil}, home, time.Now)
	got := source.FollowSessions(home)
	if _, ok := got["s_endedend01"]; !ok || len(got) != 1 {
		t.Fatalf("after the sweep: %v", got)
	}
}

// A session whose tmux server was killed under a live helper is reported
// removed, and can still be restored: forgetting it keeps what it
// followed. One that is gone for good loses it.
func TestForgetKeepsARestorableSessionsRecord(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	saveOld(t, home, "s_endedend03")
	saveOld(t, home, "s_gonegone04")
	e := New(Config{TogoHome: home, Sessions: restorableSessions{fakeSessions{}, []string{"s_endedend03"}, nil}, Now: time.Now})
	e.Forget("s_endedend03")
	e.Forget("s_gonegone04")
	got := source.FollowSessions(home)
	if _, ok := got["s_endedend03"]; !ok || len(got) != 1 {
		t.Fatalf("after forgetting: %v", got)
	}
}
