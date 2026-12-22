package engine

import (
	"context"
	"testing"

	"github.com/gettogo/togo/helper/internal/gitx"
	"github.com/gettogo/togo/helper/internal/session"
)

// A session first seen with no folder has its agent's records looked for
// where its pane started. What is done in the session keeps the folder as
// read, and is not told of the other one.
func TestRecordsDirIsOnlyForRecords(t *testing.T) {
	t.Parallel()
	const id = "s_recordsdir"
	home, start, now := t.TempDir(), t.TempDir(), t.TempDir()
	for _, c := range []struct{ name, cwd, hint, records string }{
		{"no folder", "", start, start},
		{"a readable folder", now, "", now},
		{"the server's folder", now, start, start},
	} {
		var asked []string
		e := New(Config{Home: home, Log: &Log{NewEpoch: func() string { return "e1" }},
			RecordsDir: func(_ context.Context, info session.Session) string {
				if info.ID != id || info.Cwd != c.cwd {
					t.Errorf("%s: asked for %+v", c.name, info)
				}
				return c.hint
			},
			Git: func(_ context.Context, dir string) (gitx.Status, error) {
				asked = append(asked, dir)
				return gitx.Status{}, nil
			}})
		ctx, cancel := context.WithCancel(e.ctx)
		s := newSess(ctx, cancel, e, session.Session{ID: id, Agent: "pi", Managed: true, Cwd: c.cwd, Command: []string{"pi"}})
		t.Cleanup(s.cancel)
		if s.ad == nil {
			t.Fatal("no adapter")
		}
		records, mapper := s.recordsEnvLocked(), s.mapperEnvLocked()
		if records.Cwd != c.records || records.Vars["cwd"] != c.records || records.Vars["cwd_key"] != CwdKey(c.records) || mapper.Cwd != c.records {
			t.Errorf("%s: records in %q (%q), mappers in %q, want %q", c.name, records.Cwd, records.Vars["cwd"], mapper.Cwd, c.records)
		}
		e.refreshChanges(context.Background(), s)
		if s.env.Cwd != c.cwd || s.env.Vars["cwd"] != c.cwd || s.templateDataLocked(nil)["cwd"] != c.cwd || len(asked) != 1 || asked[0] != c.cwd {
			t.Errorf("%s: acts in %q (%v), git asked in %q, want %q", c.name, s.env.Cwd, s.templateDataLocked(nil)["cwd"], asked, c.cwd)
		}
		if got := s.filesDir(context.Background()); got != c.cwd {
			t.Errorf("%s: files of %q, want %q", c.name, got, c.cwd)
		}
	}
}

// The pane is read again after the listing a session was first seen in.
// When the listing did not say where the session is, that later reading
// comes before the folder the pane started in, unless it does not say
// either.
func TestRecordsDirPrefersTheLaterPaneFolder(t *testing.T) {
	t.Parallel()
	const id = "s_recordsdi2"
	home, start, moved, server := t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir()
	for _, c := range []struct {
		name, listed, pane string
		noStart            bool
		want               string
	}{
		{"empty, then moved", "", moved, false, moved},
		{"the server's folder, then moved", server, moved, false, moved},
		{"empty, then where it started", "", start, false, start},
		{"empty, then the server's folder", "", server, false, start},
		{"the server's folder twice", server, server, false, start},
		{"empty twice", "", "", false, start},
		{"empty, then moved, the start not known", "", moved, true, moved},
		{"listed where it is, moved since", moved, start, false, moved},
	} {
		e := New(Config{Home: home, Log: &Log{NewEpoch: func() string { return "e1" }},
			Pane: func(context.Context, string) (PaneInfo, error) {
				return PaneInfo{TTY: "/dev/ttys001", Command: "aider", Path: c.pane}, nil
			},
			RecordsDir: func(_ context.Context, info session.Session) string {
				if !c.noStart && (info.Cwd == "" || info.Cwd == server) {
					return start
				}
				return ""
			}})
		ctx, cancel := context.WithCancel(e.ctx)
		s := newSess(ctx, cancel, e, session.Session{ID: id, Agent: "aider", Managed: true, Cwd: c.listed, Command: []string{"aider"}})
		t.Cleanup(s.cancel)
		if s.ad == nil {
			t.Fatal("no adapter")
		}
		if got := s.recordsEnvLocked().Cwd; got != c.want {
			t.Errorf("%s: records in %q, want %q", c.name, got, c.want)
		}
		if s.env.Cwd != c.listed {
			t.Errorf("%s: acts in %q, want %q as listed", c.name, s.env.Cwd, c.listed)
		}
	}
}
