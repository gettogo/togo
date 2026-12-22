package source

import (
	"context"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/gettogo/togo/helper/internal/harness"
)

// The first look at a session's pane failed, with neighbours of the kind
// in the folder and their files closed: the pane is asked again, and the
// file its command names is read.
func TestExclusivePaneAskedAgainAfterAFailedLook(t *testing.T) {
	env, envB, h := neighbours(t)
	x := filepath.Join(h, "x.jsonl")
	var asked atomic.Int32
	env.PaneVars = func(context.Context) map[string]string {
		if asked.Add(1) == 1 {
			return map[string]string{VarTTY: ""}
		}
		return map[string]string{VarTTY: "/dev/ttys001", VarPaneCommand: "pi --session " + x}
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c := watch(ctx, folderSpec(h), env)
	b := watch(ctx, folderSpec(h), envB)
	writeLine(t, filepath.Join(h, "b.jsonl"), `{"f":"b1"}`)
	writeLine(t, x, `{"f":"x1"}`)
	if got := c.wait(t, 1); got[0] != `{"f":"x1"}` {
		t.Fatalf("read %v", got)
	}
	none(t, 20*globEvery, "B", b)
}

// The file the helper started the agent on counts without the pane.
func TestExclusiveLaunchFileWithoutThePane(t *testing.T) {
	env, envB, h := neighbours(t)
	x := filepath.Join(h, "x.jsonl")
	env.Vars[VarLaunchFile] = x
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c := watch(ctx, folderSpec(h), env)
	b := watch(ctx, folderSpec(h), envB)
	writeLine(t, x, `{"f":"x1"}`)
	if got := c.wait(t, 1); got[0] != `{"f":"x1"}` {
		t.Fatalf("read %v", got)
	}
	none(t, 20*globEvery, "B", b)
}

// The helper remembers starting the agent on X, and the person respawned it
// on Y before this watch, whose first looks at the pane fail. Once the pane
// answers, Y is the session's file and X is let go: with nothing of X read
// when the first look again answers, and after X when a later one does.
func TestExclusivePaneOutranksTheRememberedLaunchFile(t *testing.T) {
	for _, tc := range []struct {
		name  string
		fails int32
		saved bool // the session followed X before
		want  []string
	}{
		{"the first look again", 0, false, []string{`{"f":"y1"}`}},
		{"the first look again, X followed before", 0, true, []string{`{"f":"y1"}`}},
		{"a later look", 5, false, []string{`{"f":"x1"}`, `{"f":"y1"}`}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env, _, h := neighbours(t)
			x, y := filepath.Join(h, "x.jsonl"), filepath.Join(h, "y.jsonl")
			env.Vars[VarLaunchFile] = x
			if tc.saved {
				saveFollow(env, x)
			}
			var asked atomic.Int32
			env.PaneVars = func(context.Context) map[string]string {
				if asked.Add(1) <= tc.fails {
					return map[string]string{VarTTY: ""}
				}
				return map[string]string{VarTTY: "/dev/ttys001", VarPaneCommand: "pi --session " + y}
			}
			writeLine(t, x, `{"f":"x1"}`)
			writeLine(t, y, `{"f":"y1"}`)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			c := watch(ctx, folderSpec(h), env)
			got := c.wait(t, len(tc.want))
			for i, w := range tc.want {
				if got[i] != w {
					t.Fatalf("read %v, want %v", got, tc.want)
				}
			}
			writeLine(t, x, `{"f":"x2"}`)
			stays(t, c, len(tc.want), 10*globEvery, "after the pane named the file")
			if owns(env.SessionID, x) || !owns(env.SessionID, y) {
				t.Fatal("the remembered file is still claimed, or the pane's is not")
			}
		})
	}
}

// A /new proven since the start stands against the pane's older command,
// and a pane that names no file leaves the remembered one.
func TestExclusivePaneAnswerKeepsWhatIsKnown(t *testing.T) {
	for _, tc := range []struct{ name, command, proven, want string }{
		{"a proven /new", "pi --session X", "y.jsonl", `{"f":"y1"}`},
		{"a command without a file", "pi", "", `{"f":"x1"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env, _, h := neighbours(t)
			x, y := filepath.Join(h, "x.jsonl"), filepath.Join(h, "y.jsonl")
			env.Vars[VarLaunchFile] = x
			if tc.proven != "" {
				saveFollow(env, filepath.Join(h, tc.proven))
			}
			env.PaneVars = func(context.Context) map[string]string {
				return map[string]string{VarTTY: "/dev/ttys001", VarPaneCommand: strings.Replace(tc.command, "X", x, 1)}
			}
			writeLine(t, x, `{"f":"x1"}`)
			writeLine(t, y, `{"f":"y1"}`)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			c := watch(ctx, folderSpec(h), env)
			if got := c.wait(t, 1); got[0] != tc.want {
				t.Fatalf("read %v, want %s", got, tc.want)
			}
			stays(t, c, 1, 10*globEvery, "after the pane answered")
		})
	}
}

// A file the pane's command names outranks the one the helper remembers.
func TestArgFileLaunchFile(t *testing.T) {
	for _, c := range []struct{ cmd, launch, want string }{
		{"pi --session /a/y.jsonl", "/a/x.jsonl", "/a/y.jsonl"},
		{"", "/a/x.jsonl", "/a/x.jsonl"},
		{"pi", "/a/x.jsonl", "/a/x.jsonl"},
		{"pi", "x.jsonl", ""},
	} {
		if got := argFile(harness.Env{Vars: map[string]string{VarPaneCommand: c.cmd, VarLaunchFile: c.launch}}); got != c.want {
			t.Errorf("argFile(%q, %q) = %q, want %q", c.cmd, c.launch, got, c.want)
		}
	}
}
