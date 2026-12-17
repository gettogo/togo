package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/tmux/tmuxtest"
	"github.com/gettogo/togo/helper/internal/wire"
	"github.com/gettogo/togo/helper/internal/wire/workspace"
)

// Each stand-in lives outside the daemon. Keep the pane, the agent's
// counter and the workspace on disk alive across the daemon's death.
func answerHome(t *testing.T) (home, root string) {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(root, "bin")
	if err := os.Mkdir(bin, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".profile"), []byte("export PATH=\"$HOME/bin:$PATH\"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	// The app server socket also has to fit under this path on Darwin.
	t.Setenv("TMPDIR", "/tmp")
	home = shortHome(t)
	tmp, err := os.MkdirTemp("/tmp", "tgans")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(tmp) })
	t.Setenv("TMUX", "")
	t.Setenv("TMUX_TMPDIR", tmp)
	tm := tmuxtest.New(t)
	t.Setenv("TOGO_TMUX_LABEL", tm.Socket[1])
	t.Setenv("HOME", root)
	t.Setenv("SHELL", "/bin/sh")
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	return home, root
}

func awaitAnswer(t *testing.T, w *wsClient, session string) (*workspace.Conversation, *workspace.Request) {
	t.Helper()
	return awaitNewAnswer(t, w, session, "")
}
func awaitNewAnswer(t *testing.T, w *wsClient, session, previous string) (*workspace.Conversation, *workspace.Request) {
	t.Helper()
	var last string
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		var page workspace.Page
		w.must(wire.MethodWorkspaceRead, workspace.Read{View: "snapshot"}, &page)
		for _, it := range page.Items {
			c, ok := it.(*workspace.Conversation)
			if !ok || c.SessionID != session || c.Availability != "online" {
				continue
			}
			last = "online without a request"
			for _, item := range page.Items {
				q, ok := item.(*workspace.Request)
				if !ok || q.ConversationID != c.ID {
					continue
				}
				last = q.State + "/" + q.ResponseMode
				if q.ID != previous && q.State == "open" && q.ResponseMode == "live" && len(q.Choices) > 0 {
					return c, q
				}
			}
		}
	}
	t.Fatalf("no live question in %s (last state %q)", session, last)
	return nil, nil
}

func answerFor(c *workspace.Conversation, q *workspace.Request, id string) workspace.Command {
	return workspace.Command{Op: "answer", CommandID: id, ConversationID: c.ID, Generation: c.Generation, RunID: q.RunID, RequestID: q.ID, RequestRev: q.Rev, ChoiceID: q.Choices[0].ID}
}
