package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness/sessiongen"
	"github.com/gettogo/togo/helper/internal/wire"
	"github.com/gettogo/togo/helper/internal/wire/workspace"
)

// Bind the terminal to a named conversation through Claude's SessionStart.
// Until the transcript arrives the workspace refuses even a live answer.
func startAnswerClaude(t *testing.T, w *wsClient, home, root, session string) string {
	t.Helper()
	l, err := sessiongen.Write(root, &sessiongen.Claude{}, sessiongen.Script{
		Seed: 61, Start: time.Now().Add(-time.Minute), Cwd: root, Turns: []sessiongen.Turn{{Say: 40}},
	})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(map[string]string{
		"hook_event_name": "SessionStart", "source": "startup", "cwd": root,
		"session_id": strings.TrimSuffix(filepath.Base(l.Main()), ".jsonl"), "transcript_path": l.Main(),
	})
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), togoBin, "hook", "claude", "SessionStart")
	cmd.Env = append(os.Environ(), "TOGO_HOME="+home, "TOGO_SESSION="+session, "TOGO_AGENT=claude")
	cmd.Stdin = bytes.NewReader(raw)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("SessionStart: %v: %s", err, out)
	}
	var last *workspace.Conversation
	for deadline := time.Now().Add(15 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		var page workspace.Page
		w.must(wire.MethodWorkspaceRead, workspace.Read{View: "snapshot"}, &page)
		for _, item := range page.Items {
			if c, ok := item.(*workspace.Conversation); ok && c.SessionID == session && c.Availability == "online" {
				last = c
				if c.LatestMessageID != "" {
					return l.Main()
				}
			}
		}
	}
	t.Fatalf("Claude not ready to answer: %+v", last)
	return ""
}

// The hook is the real blocking CLI, in a separate process. The stand-in
// Claude sees its stdout, so a second decision or no decision is a failure
// even if the workspace receipt says the answer was applied.
func waitingClaudeHook(t *testing.T, home, session string) <-chan []byte {
	t.Helper()
	// The hook waits only when a foreground subscriber can answer.
	legacyClient(t, home).must("events.subscribe", map[string]any{}, nil)
	ctx, cancel := context.WithCancel(t.Context())
	cmd := exec.CommandContext(ctx, togoBin, "hook", "claude", "PermissionRequest", "--block")
	cmd.Env = append(os.Environ(), "TOGO_HOME="+home, "TOGO_SESSION="+session, "TOGO_AGENT=claude")
	cmd.Stdin = strings.NewReader(`{"hook_event_name":"PermissionRequest","tool_name":"Bash","tool_input":{"command":"pwd"}}`)
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := cmd.Start(); err != nil {
		cancel()
		t.Fatal(err)
	}
	done := make(chan []byte, 1)
	go func() {
		defer close(done)
		if cmd.Wait() == nil {
			done <- out.Bytes()
		}
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	return done
}

func wantClaudeDecision(t *testing.T, done <-chan []byte, want string) {
	t.Helper()
	select {
	case raw, ok := <-done:
		if ok && want == "" && len(raw) == 0 {
			return
		}
		if !ok {
			t.Fatal("Claude permission hook failed")
		}
		var reply struct {
			HookSpecificOutput struct {
				HookEventName string
				Decision      struct{ Behavior string }
			}
		}
		if err := json.Unmarshal(raw, &reply); err != nil {
			t.Fatalf("want exactly one Claude decision: %v", err)
		}
		got := reply.HookSpecificOutput
		if got.HookEventName != "PermissionRequest" || got.Decision.Behavior != want {
			t.Fatalf("Claude received %q %q, want PermissionRequest %q", got.HookEventName, got.Decision.Behavior, want)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Claude hook never returned")
	}
}

// Two cuts have no external signal. Admission runs straight into Claim,
// and the hook can receive the answer on either side of the commit.
// Attach a stop to the existing transaction test hook in the first
// daemon only. Recovery and both hook processes use the ordinary binary.
func answerStepBinary(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	src, err := filepath.Abs("testdata/answersteps/steps.go")
	if err != nil {
		t.Fatal(err)
	}
	file, err := filepath.Abs("../../internal/workspace/store/answersteps.go")
	if err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(map[string]any{"Replace": map[string]string{file: src}})
	if err != nil {
		t.Fatal(err)
	}
	overlay := filepath.Join(dir, "overlay.json")
	if err := os.WriteFile(overlay, b, 0600); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(dir, "togo")
	if out, err := exec.CommandContext(t.Context(), "go", "build", "-overlay", overlay, "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("building daemon with transaction stops: %v: %s", err, out)
	}
	return bin
}

func TestKillAnswerClaude(t *testing.T) {
	// claim.loaded is after admission committed and before any claim
	// write. proof.applied is after acknowledgement, inside the commit
	// that would make that acknowledgement durable.
	bin := answerStepBinary(t)
	t.Run("before_claim", func(t *testing.T) { killClaudeAnswer(t, bin, "claim.loaded") })
	t.Run("after_ack", func(t *testing.T) { killClaudeAnswer(t, bin, "proof.applied") })
	t.Run("after_commit", func(t *testing.T) { killClaudeAnswer(t, togoBin, "") })
}

// Keep an identical permission request waiting across the replay. Only
// an explicit answer to the new request may reach the second hook.
func killClaudeAnswer(t *testing.T, bin, step string) {
	t.Setenv("TOGO_TEST_ANSWER_STEP", step)
	home, root := answerHome(t)
	const script = `#!/bin/sh
if [ "$1" = "--version" ]; then echo '2.1.329 (Claude Code)'; exit 0; fi
exec sleep 600
`
	if err := os.WriteFile(filepath.Join(root, "bin", "claude"), []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	runWorkspaceDaemonFrom(t, bin, home, true)
	awaitWorkspace(t, home)
	w := dialWorkspace(t, home)
	var sess struct{ ID string }
	w.must("session.create", wire.SessionCreateParams{Agent: "claude", Cwd: root, Muted: true}, &sess)
	startAnswerClaude(t, w, home, root, sess.ID)
	first := waitingClaudeHook(t, home, sess.ID)
	c, q := awaitAnswer(t, w, sess.ID)
	cmd := answerFor(c, q, "hook-allow")
	var before workspace.Receipt
	if step != "" {
		w.send(wire.MethodWorkspaceCommand, cmd)
		for end := time.Now().Add(12 * time.Second); ; time.Sleep(10 * time.Millisecond) {
			if b, _ := os.ReadFile(filepath.Join(home, "at-step")); string(b) == step {
				break
			}
			if time.Now().After(end) {
				t.Fatalf("no stop at %s", step)
			}
		}
	} else {
		if r := commandPi(w, cmd); r.State != "accepted" {
			t.Fatalf("answer: %+v", r)
		}
		waitPiReceipt(w, cmd.CommandID, "applied")
		before = readPiReceipt(t, w, cmd.CommandID)
	}
	if step != "claim.loaded" {
		wantClaudeDecision(t, first, "allow")
	}
	w2, start := killAndRecover(t, home)
	if step == "claim.loaded" {
		wantClaudeDecision(t, first, "")
	}
	waitForAnswerSession(w2, c)
	second := waitingClaudeHook(t, home, sess.ID)
	c2, q2 := awaitNewAnswer(t, w2, sess.ID, q)
	after := readPiReceipt(t, w2, cmd.CommandID)
	if step == "proof.applied" {
		for end := time.Now().Add(9 * time.Second); after.State == "uncertain" && after.Reason == "delivery_unknown" && time.Now().Before(end); {
			time.Sleep(50 * time.Millisecond)
			after = readPiReceipt(t, w2, cmd.CommandID)
		}
	}
	if after.RequestID != q.ID {
		t.Fatalf("wrong request: %+v", after)
	}
	switch step {
	case "claim.loaded":
		if after.State != "withdrawn" || after.Reason != "not_sent" {
			t.Fatalf("before claim: %+v", after)
		}
	case "proof.applied":
		if after.State != "settled" || after.Reason != "closed_unknown" {
			t.Fatalf("ack before commit: %+v", after)
		}
	default:
		if before.State != "applied" || after != before {
			t.Fatalf("after commit: %+v, was %+v", after, before)
		}
	}
	if c2.ID != c.ID || q2.ID == q.ID || q2.Question != q.Question || len(q2.Choices) != 2 {
		t.Fatalf("expected the same question in a new request: %+v", q2)
	}
	if replay := commandPi(w2, cmd); replay != after {
		t.Fatalf("replay receipt: %+v, was %+v", replay, after)
	}
	settleKill(t, start, 3*time.Second)
	select {
	case <-second:
		t.Fatal("the second hook returned without its own answer")
	default:
	}
	deny := answerFor(c2, q2, "hook-deny")
	deny.ChoiceID = q2.Choices[1].ID
	if r := commandPi(w2, deny); r.State != "accepted" {
		t.Fatalf("deny: %+v", r)
	}
	wantClaudeDecision(t, second, "deny")
	waitPiReceipt(w2, deny.CommandID, "applied")
	if got := readPiReceipt(t, w2, cmd.CommandID); got != after {
		t.Fatalf("first receipt changed: %+v", got)
	}
}
