package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/wire"
	"github.com/gettogo/togo/helper/internal/wire/workspace"
)

// Replacing the agent itself is different from replacing the helper.
// Proof from the new process must stay in the resumed conversation.
func TestWorkspacePromptAfterAgentRestart(t *testing.T) {
	for _, agent := range []string{"pi", "opencode"} {
		t.Run(agent, func(t *testing.T) {
			var home string
			if agent == "pi" {
				home = piHome(t)
			} else {
				home = openCodeHome(t)
				t.Setenv("TOGO_STANDIN_SINGLE_SESSION", "1")
			}
			runWorkspaceDaemon(t, home, true)
			awaitWorkspace(t, home)
			w := dialWorkspace(t, home)
			var sess struct{ ID string }
			w.must("session.create", wire.SessionCreateParams{Agent: agent, Cwd: os.Getenv("HOME"), Muted: true}, &sess)
			idle := func() *workspace.Conversation {
				t.Helper()
				if agent == "pi" {
					c, _ := piChat(w, false)
					return c
				}
				c, _ := openCodeChat(w, "send", false)
				return c
			}
			send := func(c *workspace.Conversation, text string) {
				t.Helper()
				rec := commandPi(w, workspace.Command{Op: "send", CommandID: text, ConversationID: c.ID, Generation: c.Generation, Mode: "now", Content: &workspace.Content{Text: text}})
				if rec.State != "accepted" {
					t.Fatal(text, rec.State, rec.Reason)
				}
				waitPiReceipt(w, text, "applied")
			}
			before := idle()
			send(before, "before")
			idle()
			native := "private-pi"
			if agent == "opencode" {
				data, err := os.ReadFile(filepath.Join(home, "run", "harness", sess.ID+".conversation"))
				if err != nil || len(data) == 0 {
					t.Fatal("no native conversation")
				}
				native = strings.TrimSpace(string(data))
			}
			var res struct{ Result string }
			w.must("harness.action", map[string]any{"id": sess.ID, "action": "resume", "args": map[string]string{"id": native}}, &res)
			if res.Result != "relaunched" {
				t.Fatal("resume", res.Result)
			}
			for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
				c := idle()
				if c.Generation == before.Generation {
					continue
				}
				if c.ID != before.ID || !slices.Contains(c.Actions, "send") {
					t.Fatal("resume lost conversation or send")
				}
				send(c, "after")
				if agent == "pi" {
					checkPiFile(t, []string{"desk", "before", "after"})
				}
				return
			}
			t.Fatal("agent generation did not change")
		})
	}
}
