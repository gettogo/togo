package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/wire"
	"github.com/gettogo/togo/helper/internal/wire/workspace"
)

// awaitPiAvailability blocks until the conversation is recorded as
// available, and returns it.
func awaitPiAvailability(t *testing.T, w *wsClient, id, availability string) *workspace.Conversation {
	t.Helper()
	var last *workspace.Conversation
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		var page workspace.Page
		w.must(wire.MethodWorkspaceRead, workspace.Read{View: "snapshot"}, &page)
		for _, it := range page.Items {
			if c, ok := it.(*workspace.Conversation); ok && c.ID == id {
				if last = c; c.Availability == availability {
					return c
				}
			}
		}
	}
	t.Fatalf("conversation %s is %+v, want it %s", id, last, availability)
	return nil
}

// Only the helper's own tmux server dies; the helper goes on. The watcher
// reports the session removed and its chat ends. The person restores the
// session, which keeps its id: the chat comes back under the new Pi
// process, and a prompt sent there reaches it. Twice, as a session
// removed and restored again comes back again.
func TestWorkspaceChatComesBackAfterARestore(t *testing.T) {
	home := piHome(t)
	runWorkspaceDaemon(t, home, true)
	awaitWorkspace(t, home)
	t.Cleanup(func() {
		if !t.Failed() {
			return
		}
		if data, err := os.ReadFile(filepath.Join(home, "log", "daemon.log")); err == nil {
			t.Logf("daemon log:\n%s", data)
		}
	})
	w := dialWorkspace(t, home)
	var sess struct{ ID string }
	w.must("session.create", wire.SessionCreateParams{Agent: "pi", Cwd: os.Getenv("HOME"), Muted: true}, &sess)
	c, _ := piChat(w, false)
	label := os.Getenv("TOGO_TMUX_LABEL")
	if label == "" {
		t.Fatal("no test tmux label: refusing to kill-server on someone's own tmux")
	}
	want := []string{"desk"}
	for round := 1; round <= 2; round++ {
		if out, err := exec.Command("tmux", "-L", label, "kill-server").CombinedOutput(); err != nil {
			t.Fatalf("round %d: kill the test's tmux server: %v %s", round, err, out)
		}
		awaitPiAvailability(t, w, c.ID, "ended")
		w.must(wire.MethodSessionRestore, wire.SessionRestoreParams{ID: sess.ID, Resume: true}, &struct{}{})
		again, _ := piChat(w, false)
		if again.ID != c.ID || again.Generation == c.Generation {
			t.Fatalf("round %d: restored, the chat is %s under %s; want %s under a new process (was %s)",
				round, again.ID, again.Generation, c.ID, c.Generation)
		}
		text := fmt.Sprintf("after restore %d", round)
		id := fmt.Sprintf("restored-%d", round)
		if r := sendPi(w, id, again, "now", text); r.State != "accepted" {
			t.Fatalf("round %d: send %+v", round, r)
		}
		waitPiReceipt(w, id, "applied")
		want = append(want, text)
		c = again
	}
	checkPiFile(t, want)
}
