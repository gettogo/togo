package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/rpc"
	"github.com/gettogo/togo/helper/internal/wire"
)

// Claude keeps its dialog on screen after receiving a key. The pane
// copies every byte of input into a file that survives both daemons.
func keyAnswerRig(t *testing.T) (string, string, *wsClient, string) {
	t.Helper()
	home, root := answerHome(t)
	const claude = `#!/bin/sh
if test "$1" = --version; then echo '2.1.319 (Claude Code)'; exit 0; fi
stty -echo -icanon min 1 time 0
while ! test -f "$HOME/show"; do sleep 0.05; done
cat "$HOME/dialog"
exec cat >"$HOME/keys"
`
	write := func(name string, b []byte) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, name), b, 0700); err != nil {
			t.Fatal(err)
		}
	}
	write("bin/claude", []byte(claude))
	dialog, err := os.ReadFile("../../internal/detect/testdata/claude/real-bash-wrapped-path.txt")
	if err != nil {
		t.Fatal(err)
	}
	write("dialog", dialog)
	// Stop one invocation of tmux, just before it types or just after.
	// Every later invocation goes straight to tmux, even during recovery.
	tm, err := exec.LookPath("tmux")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("TEST_TMUX", tm)
	write("bin/tmux", []byte(`#!/bin/sh
case " $* " in
  *" send-keys "*)
    if test -f "$HOME/hold" && mkdir "$HOME/trapped" 2>/dev/null; then
      if test -s "$HOME/hold"; then "$TEST_TMUX" "$@" || exit 1; fi
      echo blocked >"$HOME/attempt"
      while test -f "$HOME/hold"; do sleep 0.05; done
      exit 1
    fi ;;
esac
exec "$TEST_TMUX" "$@"
`))
	runWorkspaceDaemon(t, home, true)
	awaitWorkspace(t, home)
	w := dialWorkspace(t, home)
	var sess struct{ ID string }
	w.must("session.create", wire.SessionCreateParams{Agent: "claude", Cwd: root, Muted: true}, &sess)
	path := startAnswerClaude(t, w, home, root, sess.ID)
	b, err := json.Marshal(map[string]any{
		"hook_event_name": "PreToolUse", "session_id": strings.TrimSuffix(filepath.Base(path), ".jsonl"),
		"cwd": root, "transcript_path": path, "tool_name": "Bash", "tool_use_id": "tool_84",
		"tool_input": map[string]string{"command": "touch a.txt"},
	})
	if err != nil {
		t.Fatal(err)
	}
	hook := exec.CommandContext(t.Context(), togoBin, "hook", "claude", "PreToolUse")
	hook.Env = append(os.Environ(), "TOGO_SESSION="+sess.ID, "TOGO_HOME="+home, "TOGO_AGENT=claude")
	hook.Stdin = bytes.NewReader(b)
	if out, err := hook.CombinedOutput(); err != nil {
		t.Fatalf("tool hook: %v: %s", err, out)
	}
	write("show", nil)
	return home, root, w, sess.ID
}

func TestKillAnswerKeys(t *testing.T) {
	for _, before := range []bool{false, true} {
		name := "after key"
		if before {
			name = "before key"
		}
		t.Run(name, func(t *testing.T) {
			home, root, w, session := keyAnswerRig(t)
			c, q := awaitAnswer(t, w, session)
			id := screenApproval(t, home, session)
			cmd := answerFor(c, q, "key-answer")
			if cmd.ChoiceID != "1" || q.Action.Command != "touch a.txt" {
				t.Fatalf("unexpected approval: %s %q", cmd.ChoiceID, q.Action.Command)
			}
			want := "1"
			if before {
				want = ""
			}
			hold := filepath.Join(root, "hold")
			if err := os.WriteFile(hold, []byte(want), 0600); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { os.Remove(hold) })
			w.send(wire.MethodWorkspaceCommand, cmd)
			for end := time.Now().Add(8 * time.Second); ; time.Sleep(10 * time.Millisecond) {
				b, _ := os.ReadFile(filepath.Join(root, "attempt"))
				data, err := os.ReadFile(filepath.Join(root, "keys"))
				if len(b) > 0 && err == nil && len(data) >= len(want) {
					break
				}
				if time.Now().After(end) {
					t.Fatalf("key hold %q, keys %q, receipt %+v", b, data, readPiReceipt(t, dialWorkspace(t, home), cmd.CommandID))
				}
			}
			check := func() {
				t.Helper()
				b, err := os.ReadFile(filepath.Join(root, "keys"))
				if err != nil || string(b) != want {
					t.Fatalf("keys %q, want %q (%v)", b, want, err)
				}
			}
			check()
			w2, _ := killAndRecover(t, home)
			if err := os.Remove(hold); err != nil {
				t.Fatal(err)
			}
			r := readPiReceipt(t, w2, cmd.CommandID)
			if r.RequestID != q.ID || r.State != "uncertain" || r.Reason != "delivery_unknown" {
				t.Fatalf("after restart: %s/%s", r.State, r.Reason)
			}
			waitForAnswerSession(w2, c)
			if rp := commandPi(w2, cmd); rp != r {
				t.Fatalf("replay: %s/%s", rp.State, rp.Reason)
			}
			time.Sleep(3 * time.Second)
			// A fresh phone answer must also see the durable doubt mark.
			if got := screenApproval(t, home, session); got != id {
				t.Fatalf("lost approval %s, got %s", id, got)
			}
			phone := legacyClient(t, home)
			raw := phone.reply(phone.send(wire.MethodApprovalAnswer, map[string]string{"requestId": id, "decision": "option:1"}))
			var reply struct {
				Error struct {
					Code int
					Data struct{ Reason string }
				}
			}
			if json.Unmarshal(raw, &reply) != nil || reply.Error.Code != rpc.CodeRefused || reply.Error.Data.Reason != wire.RefusedUnconfirmed {
				t.Fatalf("a phone retry should be refused as unconfirmed: %s", raw)
			}
			if got := readPiReceipt(t, w2, cmd.CommandID); got != r {
				t.Fatalf("receipt changed: %+v", got)
			}
			check()
		})
	}
}

func screenApproval(t *testing.T, home, session string) string {
	t.Helper()
	var list struct{ Approvals []wire.Approval }
	legacyClient(t, home).must(wire.MethodApprovalList, map[string]string{"sessionId": session}, &list)
	if len(list.Approvals) != 1 || list.Approvals[0].Source != wire.SourceScreen {
		t.Fatalf("want one screen approval, have %d", len(list.Approvals))
	}
	return list.Approvals[0].RequestID
}
