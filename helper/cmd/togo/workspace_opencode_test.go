package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/wire"
	"github.com/gettogo/togo/helper/internal/wire/workspace"
)

// Return the very first offer. A retry here would conceal a refusal
// between publishing the conversation and attaching its writer.
func openCodeChat(w *wsClient, action string, active bool) (*workspace.Conversation, *workspace.Run) {
	w.t.Helper()
	for until := time.Now().Add(20 * time.Second); time.Now().Before(until); time.Sleep(100 * time.Millisecond) {
		var page workspace.Page
		w.must(wire.MethodWorkspaceRead, workspace.Read{View: "snapshot"}, &page)
		for _, it := range page.Items {
			c, ok := it.(*workspace.Conversation)
			if !ok || c.Agent != "opencode" || c.Availability != "online" || !slices.Contains(c.Actions, action) {
				continue
			}
			if !active && c.ActiveRunID == "" {
				return c, nil
			}
			if !active {
				continue
			}
			for _, item := range page.Items {
				if r, ok := item.(*workspace.Run); ok && r.ID == c.ActiveRunID {
					return c, r
				}
			}
		}
	}
	w.t.Fatalf("OpenCode never offered %s (active %v)", action, active)
	return nil, nil
}

func openCodeHome(t *testing.T) string {
	bin := filepath.Join(t.TempDir(), "opencode")
	if out, err := exec.Command("go", "build", "-o", bin, "../togo-standin").CombinedOutput(); err != nil {
		t.Fatalf("build stand-in: %v %s", err, out)
	}
	home := piHome(t)
	if err := os.Symlink(bin, filepath.Join(os.Getenv("HOME"), "bin", "opencode")); err != nil {
		t.Fatal(err)
	}
	return home
}

func TestWorkspaceOpenCodeDelivery(t *testing.T) {
	home := openCodeHome(t)
	runWorkspaceDaemon(t, home, true)
	awaitWorkspace(t, home)
	w := dialWorkspace(t, home)
	var sess struct{ ID string }
	w.must("session.create", wire.SessionCreateParams{Agent: "opencode", Cwd: os.Getenv("HOME"), Muted: true}, &sess)
	c, _ := openCodeChat(w, "send", false)
	first := c.ID
	send := func(id, mode, text string) {
		t.Helper()
		cmd := workspace.Command{Op: "send", CommandID: id, ConversationID: c.ID, Generation: c.Generation, Mode: mode, Content: &workspace.Content{Text: text}}
		if rec := commandPi(w, cmd); rec.State != "accepted" {
			t.Fatalf("%s: %s (%s)", id, rec.State, rec.Reason)
		}
	}
	const hold = "ASK Which color?"
	send("first", "now", hold)
	waitPiReceipt(w, "first", "applied")
	c, run := openCodeChat(w, "queue", true)
	if c.ID != first || !slices.Contains(c.Actions, "stop") {
		t.Fatal("first turn changed conversation or lost Stop")
	}
	long := strings.Repeat("line ", 620) + "end"
	send("queued", "queue", long)
	stop := workspace.Command{Op: "stop", CommandID: "interrupt", ConversationID: c.ID, Generation: c.Generation, RunID: run.ID, RunRev: run.Rev}
	if rec := commandPi(w, stop); rec.State != "accepted" {
		t.Fatal(rec.State, rec.Reason)
	}
	waitPiReceipt(w, "interrupt", "applied")
	waitPiReceipt(w, "queued", "applied")
	c, _ = openCodeChat(w, "send", false)
	const multi = "first line\nsecond line\nthird"
	send("multi", "now", multi)
	waitPiReceipt(w, "multi", "applied")
	var page workspace.Page
	w.must(wire.MethodWorkspaceRead, workspace.Read{View: "messages", ConversationID: first, Direction: "after"}, &page)
	var got []string
	for _, it := range page.Items {
		if m, ok := it.(*workspace.Message); ok && m.Author == "user" {
			switch {
			case m.Item != nil && m.Item.User != nil:
				got = append(got, m.Item.User.Text)
			case m.Body != nil:
				got = append(got, *m.Body)
			default:
				t.Fatal("missing user text")
			}
		}
	}
	if !slices.Equal(got, []string{hold, long, multi}) {
		t.Fatalf("want three user prompts once, in order, got %d", len(got))
	}
}
