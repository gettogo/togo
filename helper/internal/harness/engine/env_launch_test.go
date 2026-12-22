package engine

import (
	"context"
	"errors"
	"testing"

	"github.com/gettogo/togo/helper/internal/harness/source"
	"github.com/gettogo/togo/helper/internal/session"
)

// A session's environment carries the file the helper started its agent
// on, and a way to read the pane again when the first look failed.
func TestEnvCarriesTheLaunchFileAndAPaneToAskAgain(t *testing.T) {
	t.Parallel()
	calls := 0
	e := New(Config{
		LaunchFile: func(id string) string { return "/a/" + id + ".jsonl" },
		Pane: func(context.Context, string) (PaneInfo, error) {
			calls++
			if calls == 1 {
				return PaneInfo{}, errors.New("tmux is slow")
			}
			return PaneInfo{TTY: "/dev/ttys001", Command: "pi --session /a/b.jsonl"}, nil
		},
	})
	env := e.envFor(t.Context(), session.Session{ID: "s_launchfil1", Cwd: t.TempDir()})
	if env.Vars[source.VarLaunchFile] != "/a/s_launchfil1.jsonl" || env.Vars[source.VarPaneCommand] != "" || env.PaneVars == nil {
		t.Fatalf("env %v, pane reader %v", env.Vars, env.PaneVars != nil)
	}
	if v := env.PaneVars(context.Background()); v[source.VarPaneCommand] != "pi --session /a/b.jsonl" {
		t.Fatalf("asked again: %v", v)
	}
}
