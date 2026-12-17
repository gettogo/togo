package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/wire"
	"github.com/gettogo/togo/helper/internal/wire/workspace"
)

// slowPaneLooks puts a tmux in front of the real one, in the test home's
// bin, whose look for a session's agent pane takes 0.3 s and fails until
// the file joined exists in the home: a busy machine where the first
// looks for the agent's process fail.
func slowPaneLooks(t *testing.T, root string) {
	t.Helper()
	real, err := exec.LookPath("tmux")
	if err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\ncase \"$*\" in *pane_active*pane_tty*pane_pid*pane_start_command*)\n" +
		"  if [ ! -e \"$HOME/joined\" ]; then sleep 0.3; exit 1; fi ;;\nesac\nexec '" + real + "' \"$@\"\n"
	if err := os.WriteFile(filepath.Join(root, "bin", "tmux"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
}

// conversationsOf counts the conversations of a session in a snapshot.
func conversationsOf(w *wsClient, session string) int {
	w.t.Helper()
	n := 0
	var page workspace.Page
	w.must(wire.MethodWorkspaceRead, workspace.Read{View: "snapshot"}, &page)
	for {
		for _, it := range page.Items {
			if c, ok := it.(*workspace.Conversation); ok && c.SessionID == session && c.SupersededBy == "" {
				n++
			}
		}
		if page.Next == "" {
			return n
		}
		w.must(wire.MethodWorkspaceRead, workspace.Read{View: "snapshot", Page: page.Next}, &page)
	}
}

// The daemon's looks for the Codex agent's process fail, slowly, until it
// has joined the agent, so what the agent waits on is read ahead of the
// batches queued behind the looks. The chat is one conversation, with its
// turn and question, and the answer reaches the agent once.
func TestSeqCodexFoundLate(t *testing.T) {
	_, w, a, session := startSeqCodexLooking(t, true)
	a.ask(t, w, session)
	conv, req := awaitAnswer(t, w, session)
	if n := conversationsOf(w, session); n != 1 {
		t.Fatalf("the session has %d conversations, want 1", n)
	}
	w.send(wire.MethodWorkspaceCommand, answerFor(conv, req, "late-ans"))
	for deadline := time.Now().Add(15 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		if n, _, _ := a.counts(); n >= 1 {
			time.Sleep(300 * time.Millisecond)
			if n, _, _ := a.counts(); n != 1 {
				t.Fatalf("the answer reached the agent %d times", n)
			}
			return
		}
	}
	r, e := lookReceipt(t, w, "late-ans")
	t.Fatalf("answer never reached the agent; receipt %s/%s error %v", r.State, r.Reason, e)
}
