package source

import (
	"context"
	"path/filepath"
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
