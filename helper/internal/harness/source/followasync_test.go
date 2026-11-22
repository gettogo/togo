package source

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/gettogo/togo/helper/internal/harness"
)

func asyncEnv(t *testing.T, id string) harness.Env {
	home := t.TempDir()
	t.Cleanup(FlushFollowed) // before the folder goes
	return harness.Env{SessionID: id, Vars: map[string]string{VarTogoHome: home}}
}

// What was handed over is on disk when the flush returns, and the newest
// value of a name is the one left.
func TestSaveFollowedAsyncFlushWritesTheNewest(t *testing.T) {
	env := asyncEnv(t, "s_async0001")
	for i := range 100 {
		SaveFollowedAsync(env, "codex", "v"+strconv.Itoa(i))
	}
	FlushFollowed()
	if got := LoadFollowed(env, "codex"); got != "v99" {
		t.Fatalf("read %q, want v99", got)
	}
}

// A removed session's file is not recreated by a write that was pending or
// under way when it was removed.
func TestRemoveFollowsCancelsPendingWrites(t *testing.T) {
	env := asyncEnv(t, "s_async0002")
	other := harness.Env{SessionID: "s_async0003", Vars: env.Vars}
	for i := range 300 {
		SaveFollowedAsync(env, "codex", "v"+strconv.Itoa(i))
		SaveFollowedAsync(other, "codex", "keep")
		RemoveFollows(env.Vars[VarTogoHome], env.SessionID)
		FlushFollowed()
		p := filepath.Join(env.Vars[VarTogoHome], "run", "follow-s_async0002.codex.json")
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Fatalf("round %d: the removed session's file is back: %v", i, err)
		}
		if LoadFollowed(other, "codex") != "keep" {
			t.Fatalf("round %d: another session's write was lost", i)
		}
	}
}
