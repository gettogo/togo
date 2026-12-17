package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/tmux/tmuxtest"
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
	return awaitNewAnswer(t, w, session, nil)
}
func awaitNewAnswer(t *testing.T, w *wsClient, session string, previous *workspace.Request) (*workspace.Conversation, *workspace.Request) {
	t.Helper()
	var c *workspace.Conversation
	var q *workspace.Request
	lookUntil(w, 20*time.Second, "a live question in "+session, func(s seen) bool {
		c = s.convs[session]
		if c == nil || c.Availability != "online" {
			return false
		}
		// A request seen before the transcript can temporarily live in
		// an unnamed conversation. Replay only after it has moved to
		// the original, named conversation.
		if previous != nil && c.ID != previous.ConversationID {
			return false
		}
		for _, r := range s.open[c.ID] {
			if (previous == nil || r.ID != previous.ID) && r.ResponseMode == "live" && len(r.Choices) > 0 {
				q = r
				return true
			}
		}
		return false
	})
	return c, q
}

func waitForAnswerSession(w *wsClient, before *workspace.Conversation) {
	w.t.Helper()
	lookUntil(w, 15*time.Second, "reconnect to "+before.SessionID, func(s seen) bool {
		c := s.convs[before.SessionID]
		return c != nil && c.ID == before.ID && c.Availability == "online"
	})
}

func answerFor(c *workspace.Conversation, q *workspace.Request, id string) workspace.Command {
	return workspace.Command{Op: "answer", CommandID: id, ConversationID: c.ID, Generation: c.Generation, RunID: q.RunID, RequestID: q.ID, RequestRev: q.Rev, ChoiceID: q.Choices[0].ID}
}
