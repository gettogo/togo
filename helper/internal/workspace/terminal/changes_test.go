package terminal

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/gitx"
	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/wire/workspace"
	"github.com/gettogo/togo/helper/internal/workspace/store"
)

func TestAnEndedTurnPublishesTheMentionedFolderChange(t *testing.T) {
	dir := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(gitx.Env(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git: %v %s", err, out)
		}
	}
	write := func(name, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	git("init", "-q")
	write("a", "before\n")
	write("b", "untouched\n")
	git("add", "a", "b")
	git("-c", "user.name=test", "-c", "user.email=test@example.com", "commit", "-qm", "base")
	write("a", "after\n")
	write("b", "not mentioned\n")
	r := newRig(t, t.TempDir(), Options{})
	defer r.close()
	r.session("s1", "codex", dir, 4)
	turn := harness.Item{ID: "u", TurnID: "u", Kind: harness.KindTurn, At: t0, Turn: &harness.TurnBody{State: harness.StateRunning, Started: t0}}
	tool := harness.Item{ID: "step", TurnID: "u", Kind: harness.KindTool, At: t0, Tool: &harness.ToolBody{
		CallID: "call", Name: "edit", Title: "Edit", State: harness.StateOK, Started: t0, Files: []harness.FileChange{{Path: "a"}, {Path: "../not-a-project-file"}},
	}}
	publishCodex(r, "s1", "n", 0, turn, tool)
	turn.Turn = &harness.TurnBody{State: harness.StateOK, Started: t0}
	publishCodex(r, "s1", "n", 0, turn)
	for until := time.Now().Add(15 * time.Second); ; {
		page, err := r.st.Snapshot(t.Context(), store.SnapshotRequest{})
		if err != nil {
			t.Fatal(err)
		}
		for _, item := range page.Items {
			c, ok := item.(*workspace.Change)
			if !ok {
				continue
			}
			if c.Path != "a" || c.ConversationID != ConversationID(host, "s1", "n") {
				t.Fatal(c)
			}
			patch, err := r.st.Patch(t.Context(), store.PatchRequest{ChangeID: c.ID, ChangeRev: c.Rev})
			if err != nil {
				t.Fatal(err)
			}
			text := patch.Items[0].(*workspace.Chunk).Text
			if !strings.Contains(text, "-before\n+after\n") || strings.Contains(text, "not mentioned") {
				t.Fatal(text)
			}
			return
		}
		if time.Now().After(until) {
			t.Fatal("no folder change after the turn ended")
		}
		time.Sleep(20 * time.Millisecond)
	}
}
