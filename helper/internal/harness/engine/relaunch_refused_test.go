package engine

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/spec"
	"github.com/gettogo/togo/helper/internal/session"
)

// A relaunch the session service refuses, because another start took the
// id's place, changes nothing the engine keeps by id: the conversation a
// helper restart loads and the argv a rebuilt session reads stay.
func TestARefusedRelaunchKeepsWhatTheIDHolds(t *testing.T) {
	t.Parallel()
	const id = "s_relrefusab"
	home := t.TempDir()
	e := newSeq(t, id, &seqPane{}, func(context.Context, string, int, []string, session.Mark) error {
		return fmt.Errorf("%w: %s was started again", session.ErrNotFound, id)
	}, func(c *Config) { c.TogoHome = home })
	s, err := e.served(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	conv := e.conversationPath(id)
	if err := os.MkdirAll(filepath.Dir(conv), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(conv, []byte("kept"), 0o600); err != nil {
		t.Fatal(err)
	}
	act := spec.Action{Routes: spec.Routes{Relaunch: &spec.Relaunch{Argv: []string{"fake", "--session", "x"}}}, Stability: "documented"}
	if res, err := e.run(context.Background(), s, "x", act, map[string]any{}); err != nil || res.Result != harness.ResultFailed {
		t.Fatalf("relaunch = %+v %v, want failed", res, err)
	}
	if b, err := os.ReadFile(conv); err != nil || string(b) != "kept" {
		t.Fatalf("the conversation of the id went with a refused relaunch: %q %v", b, err)
	}
	if argv, ok := e.relaunchedArgv(id); ok {
		t.Fatalf("a refused relaunch noted argv %v", argv)
	}
}
