package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/daemon"
	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/rpc"
	"github.com/gettogo/togo/helper/internal/sockd"
	"github.com/gettogo/togo/helper/internal/tmux/tmuxtest"
	"github.com/gettogo/togo/helper/internal/wire"
	"github.com/gettogo/togo/helper/internal/wire/workspace"
)

func piHome(t *testing.T) string {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(root, "bin")
	if out, err := exec.Command("go", "build", "-o", filepath.Join(bin, "pi"), "./testdata/pi").CombinedOutput(); err != nil {
		t.Fatalf("build pi: %v %s", err, out)
	}
	tmp, err := os.MkdirTemp("/tmp", "tgpi")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(tmp) })
	home := shortHome(t)
	t.Setenv("TMUX", "")
	t.Setenv("TMUX_TMPDIR", tmp)
	tm := tmuxtest.New(t)
	t.Setenv("TOGO_TMUX_LABEL", tm.Socket[1])
	t.Setenv("HOME", root)
	t.Setenv("SHELL", "/bin/sh")
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	t.Setenv("PI_CODING_AGENT_DIR", "")
	t.Setenv("PI_CODING_AGENT_SESSION_DIR", "")
	if err := os.WriteFile(filepath.Join(root, ".profile"), []byte("export PATH=\"$HOME/bin:$PATH\"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	return home
}

func piChat(w *wsClient, active bool) (*workspace.Conversation, *workspace.Run) {
	w.t.Helper()
	var page workspace.Page
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(150 * time.Millisecond) {
		w.must(wire.MethodWorkspaceRead, workspace.Read{View: "snapshot"}, &page)
		for _, it := range page.Items {
			c, ok := it.(*workspace.Conversation)
			if !ok || c.Agent != "pi" || c.Availability != "online" || len(c.Actions) == 0 {
				continue
			}
			if !active && c.ActiveRunID == "" {
				return c, nil
			}
			if active {
				for _, i := range page.Items {
					if r, ok := i.(*workspace.Run); ok && r.ID == c.ActiveRunID {
						return c, r
					}
				}
			}
		}
	}
	for _, it := range page.Items {
		if c, ok := it.(*workspace.Conversation); ok {
			w.t.Logf("agent %s available %s active %s actions %v", c.Agent, c.Availability, c.ActiveRunID, c.Actions)
		}
	}
	w.t.Fatalf("Pi active %t, snapshot items %d", active, len(page.Items))
	return nil, nil
}

func TestWorkspacePiDelivery(t *testing.T) {
	home := piHome(t)
	runWorkspaceDaemon(t, home, true)
	awaitWorkspace(t, home)
	w := dialWorkspace(t, home)
	var sess struct{ ID string }
	w.must("session.create", wire.SessionCreateParams{Agent: "pi", Cwd: os.Getenv("HOME"), Muted: true}, &sess)
	if sess.ID == "" {
		t.Fatal("session missing")
	}
	c, _ := piChat(w, false)
	long := strings.Repeat("line ", 310)
	multi := `some text
with another line
and one more`
	send := func(id, mode, text string) workspace.Receipt {
		return commandPi(w, workspace.Command{Op: "send", CommandID: id, ConversationID: c.ID, Generation: c.Generation, Mode: mode, Content: &workspace.Content{Text: text}})
	}
	follower := dialWorkspace(t, home)
	from := follower.follow("")
	if r := send("send1", "now", "hold"); r.State != "accepted" {
		t.Fatalf("hold %+v", r)
	}
	from = follower.until(from, "send1")
	waitPiReceipt(w, "send1", "applied")
	_, before := piChat(w, true)
	if r := send("send1", "now", "hold"); r.State != "applied" {
		t.Fatalf("duplicate %+v", r)
	}
	if r := send("denied", "now", "busy"); r.State != "refused" {
		t.Fatalf("busy %+v", r)
	}
	if r := send("send2", "queue", long); r.State != "accepted" {
		t.Fatalf("long %+v", r)
	}
	from = follower.until(from, "send2")
	if err := syscall.Kill(daemonPID(t, home), syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	waitDaemonGone(t, home)
	runWorkspaceDaemon(t, home, true)
	awaitWorkspace(t, home)
	w = dialWorkspace(t, home)
	follower = dialWorkspace(t, home)
	follower.follow(from)
	waitPiReceipt(w, "send2", "accepted")
	c, run := piChat(w, true)
	if before.ID != run.ID {
		t.Fatal("restart replaced the active run")
	}
	// Both prompts belong to the conversation. The second keeps the
	// next run open so a stale interrupt would appear in the Pi file.
	if r := send("next", "queue", "hold"); r.State != "accepted" {
		t.Fatalf("queued next turn %+v", r)
	}
	stopID := "stop1"
	target := workspace.Command{Op: "stop", CommandID: stopID, ConversationID: c.ID, Generation: c.Generation, RunID: run.ID, RunRev: run.Rev}
	stop := commandPi(w, target)
	if stop.State != "accepted" {
		t.Fatalf("stop %+v", stop)
	}
	follower.until(from, stopID)
	waitPiReceipt(w, stopID, "applied")
	waitPiReceipt(w, "send2", "applied")
	waitPiReceipt(w, "next", "applied")
	_, replacement := piChat(w, true)
	if replacement.ID == run.ID {
		t.Fatal("next turn reused the stopped run")
	}
	if r := commandPi(w, target); r.State != "applied" {
		t.Fatalf("replay %+v", r)
	}
	target.CommandID = "late"
	if r := commandPi(w, target); r.State != "applied" || r.Reason != "run_ended" {
		t.Fatalf("late Stop %+v", r)
	}
	touchPiRelease(t, ".pi-turn")
	c, _ = piChat(w, false)
	if r := send("send3", "queue", multi); r.State != "accepted" {
		t.Fatalf("multi %+v", r)
	}
	waitPiReceipt(w, "send3", "applied")
	var page workspace.Page
	w.must(wire.MethodWorkspaceRead, workspace.Read{View: "messages", ConversationID: c.ID, Direction: "after"}, &page)
	var got []string
	for _, it := range page.Items {
		if m, ok := it.(*workspace.Message); ok && m.Author == "user" {
			if m.Item != nil && m.Item.User != nil {
				got = append(got, m.Item.User.Text)
			} else if m.Body != nil {
				got = append(got, *m.Body)
			} else {
				t.Fatal("missing prompt text")
			}
		}
	}
	want := []string{"desk", "hold", long, "hold", multi}
	if !slices.Equal(got, want) {
		t.Fatalf("history has %d prompts, want %d in order", len(got), len(want))
	}
	// Pi trims the final space. The workspace above keeps it.
	want[2] = strings.TrimSpace(long)
	if n := checkPiFile(t, want); n != 1 {
		t.Fatalf("Pi recorded %d interrupts, want only the original Stop", n)
	}
}

func checkPiFile(t *testing.T, want []string) int {
	interrupts := 0
	t.Helper()
	paths, _ := filepath.Glob(filepath.Join(os.Getenv("HOME"), ".pi/agent/sessions/*/*.jsonl"))
	if len(paths) != 1 {
		t.Fatal("missing private Pi file")
	}
	data, err := os.ReadFile(paths[0])
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		var row struct {
			Message struct {
				Role, StopReason string
				Content          []struct{ Text string }
			}
		}
		if err := json.Unmarshal([]byte(line), &row); err != nil {
			t.Fatal(err)
		}
		if row.Message.StopReason == "aborted" {
			interrupts++
		}
		if row.Message.Role == "user" {
			got = append(got, row.Message.Content[0].Text)
		}
	}
	if !slices.Equal(got, want) {
		t.Fatalf("Pi saw %d prompts, want %d in order", len(got), len(want))
	}
	return interrupts
}

func commandPi(w *wsClient, c workspace.Command) workspace.Receipt {
	w.t.Helper()
	var r workspace.Receipt
	w.must(wire.MethodWorkspaceCommand, c, &r)
	return r
}

func waitPiReceipt(w *wsClient, id, state string) {
	w.t.Helper()
	var r workspace.Receipt
	for deadline := time.Now().Add(15 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		r = workspace.Receipt{}
		w.must(wire.MethodWorkspaceRead, workspace.Read{View: "receipt", CommandID: id}, &r)
		if r.State == state {
			return
		}
		if r.State != "accepted" {
			break
		}
	}
	w.t.Fatalf("%s got %s (%s), want %s", id, r.State, r.Reason, state)
}

func TestPiWithoutWorkspace(t *testing.T) {
	home := piHome(t)
	runWorkspaceDaemon(t, home, false)
	conn, err := sockd.Dial(context.Background(), daemon.SocketPath(home))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := rpc.WriteFrame(conn, []byte(helloRequest)); err != nil {
		t.Fatal(err)
	}
	w := &wsClient{c: conn, t: t, id: 1}
	if bytes.Contains(w.reply("1"), []byte("workspace.v1")) {
		t.Fatal("legacy stream negotiated the workspace")
	}
	var sess struct{ ID string }
	w.must("session.create", wire.SessionCreateParams{Agent: "pi", Cwd: os.Getenv("HOME"), Muted: true}, &sess)
	w.must("harness.describe", map[string]string{"id": sess.ID}, nil)
	var res harness.SendResult
	w.must("harness.send", harness.SendRequest{Session: sess.ID, Mode: "now", Text: "version one"}, &res)
	if res.Item.User == nil || res.Item.User.Text != "version one" {
		t.Fatal("legacy send changed")
	}
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		paths, _ := filepath.Glob(filepath.Join(os.Getenv("HOME"), ".pi/agent/sessions/*/legacy.jsonl"))
		if len(paths) == 1 {
			data, _ := os.ReadFile(paths[0])
			if bytes.Contains(data, []byte("version one")) {
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("legacy Pi did not receive the text")
		}
	}
	checkPiFile(t, []string{"desk", "version one"})
	if _, err := os.Stat(workspaceDir(home)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("workspace created with switch off", err)
	}
}

func TestWorkspacePiFirstPrompt(t *testing.T) {
	for _, first := range []string{"hold", "short"} {
		t.Run(first, func(t *testing.T) {
			testWorkspacePiFirstPrompt(t, first)
		})
	}
}

func testWorkspacePiFirstPrompt(t *testing.T, first string) {
	home := piHome(t)
	cwd := os.Getenv("HOME")
	if err := os.WriteFile(filepath.Join(cwd, "empty-chat"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	runWorkspaceDaemon(t, home, true)
	awaitWorkspace(t, home)
	w := dialWorkspace(t, home)
	var sess struct{ ID string }
	w.must("session.create", wire.SessionCreateParams{Agent: "pi", Cwd: cwd, Muted: true}, &sess)
	c, _ := piChat(w, false)
	if files, _ := filepath.Glob(filepath.Join(cwd, ".pi/agent/sessions/*/*.jsonl")); len(files) != 0 {
		t.Fatal("already named")
	}
	r := commandPi(w, workspace.Command{Op: "send", CommandID: "first", ConversationID: c.ID, Generation: c.Generation, Mode: "now", Content: &workspace.Content{Text: first}})
	if r.State != "accepted" {
		t.Fatal(r.State, r.Reason)
	}
	waitPiReceipt(w, "first", "applied")
	if first == "short" {
		// The first receipt can beat the terminal mapper to the new file.
		// Send exactly once at the first idle snapshot offering Send.
		after, _ := piChat(w, false)
		if !slices.Contains(after.Actions, "send") {
			t.Fatal("missing send", after.Actions)
		}
		second := commandPi(w, workspace.Command{Op: "send", CommandID: "second", ConversationID: after.ID, Generation: after.Generation, Mode: "now", Content: &workspace.Content{Text: "next"}})
		if second.State != "accepted" {
			t.Fatal("second send", second.State, second.Reason)
		}
		waitPiReceipt(w, "second", "applied")
		checkPiFile(t, []string{first, "next"})
		return
	}
	after, _ := piChat(w, true)
	if after.ID != c.ID || after.Generation != c.Generation || !slices.Contains(after.Actions, "stop") {
		t.Fatal("first turn did not take the name in place", after.Actions)
	}
	checkPiFile(t, []string{"hold"})
}

// A draft at the desk blocks only Send. The queued prompt and the draft
// both survive the helper, and clearing the line releases the queue.
func TestWorkspacePiDraftAcrossRestart(t *testing.T) {
	home := piHome(t)
	start := func() *wsClient {
		runWorkspaceDaemon(t, home, true)
		awaitWorkspace(t, home)
		return dialWorkspace(t, home)
	}
	w := start()
	var sess struct{ ID string }
	w.must("session.create", wire.SessionCreateParams{Agent: "pi", Cwd: os.Getenv("HOME"), Muted: true}, &sess)
	c, _ := piChat(w, false)
	keys := func(key string) {
		t.Helper()
		if err := exec.Command("tmux", "-L", os.Getenv("TOGO_TMUX_LABEL"), "send-keys", "-t", "="+sess.ID+":", key).Run(); err != nil {
			t.Fatal(err)
		}
	}
	actions := func(want ...string) {
		t.Helper()
		for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
			var page workspace.Page
			w.must(wire.MethodWorkspaceRead, workspace.Read{View: "snapshot"}, &page)
			for _, item := range page.Items {
				if chat, ok := item.(*workspace.Conversation); ok && chat.ID == c.ID && chat.Generation == c.Generation && slices.Equal(chat.Actions, want) {
					return
				}
			}
		}
		t.Fatal("missing actions", want)
	}
	send := func(id, mode string) workspace.Receipt {
		return commandPi(w, workspace.Command{Op: "send", CommandID: id, ConversationID: c.ID, Generation: c.Generation, Mode: mode, Content: &workspace.Content{Text: id}})
	}
	keys("draft")
	actions("queue")
	if r := send("later", "queue"); r.State != "accepted" || r.HoldReason != "input_unavailable" {
		t.Fatal(r)
	}
	if err := syscall.Kill(daemonPID(t, home), syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	waitDaemonGone(t, home)
	w = start()
	actions("queue")
	if r := send("blocked", "now"); r.State != "refused" || r.Reason != "There is unsent text in the terminal." {
		t.Fatal(r.State, r.Reason)
	}
	waitPiReceipt(w, "later", "accepted")
	if r := readPiReceipt(t, w, "later"); r.HoldReason != "input_unavailable" {
		t.Fatal("desk draft lost its hold over restart", r)
	}
	screen, err := exec.Command("tmux", "-L", os.Getenv("TOGO_TMUX_LABEL"), "capture-pane", "-p", "-t", "="+sess.ID+":").Output()
	if err != nil || !bytes.Contains(screen, []byte("draft")) {
		t.Fatal("the draft did not survive the restart")
	}
	checkPiFile(t, []string{"desk"})
	keys("C-u")
	waitPiReceipt(w, "later", "applied")
	actions("queue", "send")
	checkPiFile(t, []string{"desk", "later"})
}
