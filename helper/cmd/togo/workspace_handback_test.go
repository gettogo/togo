package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/daemon"
	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/rpc"
	"github.com/gettogo/togo/helper/internal/sockd"
	"github.com/gettogo/togo/helper/internal/workspace/store"
)

// The managed Pi and its transcript stay live through two helper deaths.
// Only the intervening legacy service distinguishes this from the
// ordinary restart in TestKillQueuedPromptBeforeItsClaimDeliversOnce.
func TestAnOfflineDaemonRetiresTheOldQueue(t *testing.T) {
	home, w, c, id := startBusyPi(t)
	const text = "old queue"
	if r := sendPi(w, "old", c, "queue", text); r.State != "accepted" {
		t.Fatal(r)
	}
	if err := syscall.Kill(daemonPID(t, home), syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	waitDaemonGone(t, home)

	// End the old turn while the helper is down. Exercise a fresh
	// legacy send on an idle agent, independently of its queue drain.
	touchPiRelease(t, ".pi-turn")
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(25 * time.Millisecond) {
		paths, _ := filepath.Glob(filepath.Join(os.Getenv("HOME"), ".pi/agent/sessions/*/*.jsonl"))
		if len(paths) == 1 {
			data, _ := os.ReadFile(paths[0])
			if bytes.Count(data, []byte(`"stopReason":"stop"`)) == 2 {
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("Pi did not finish the held turn")
		}
	}

	// Hold the database lock so the helper can only serve version 1.
	lock, err := openWorkspace(t.Context(), home)
	if err != nil {
		t.Fatal(err)
	}
	// Only the first attempt to retire the live queues fails. Other
	// tmux clients, including the legacy writer, work throughout.
	real, err := exec.LookPath("tmux")
	if err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(os.Getenv("HOME"), "bin")
	if err := os.Symlink(real, filepath.Join(bin, "real-tmux")); err != nil {
		t.Fatal(err)
	}
	const wrapper = `#!/bin/sh
case " $* " in
  *" set-option -s @togo_legacy "*)
    if mkdir "$HOME/first-retirement" 2>/dev/null; then exit 1; fi ;;
esac
exec "$HOME/bin/real-tmux" "$@"
`
	if err := os.WriteFile(filepath.Join(bin, "tmux"), []byte(wrapper), 0700); err != nil {
		t.Fatal(err)
	}
	runWorkspaceDaemon(t, home, true)
	conn, err := sockd.Dial(t.Context(), daemon.SocketPath(home))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := rpc.WriteFrame(conn, []byte(helloOffer)); err != nil {
		t.Fatal(err)
	}
	legacy := &wsClient{c: conn, t: t, id: 1}
	if bytes.Contains(legacy.reply("1"), []byte("workspace.v1")) {
		t.Fatal("workspace still online")
	}
	legacy.must("harness.describe", map[string]string{"id": id}, nil)
	legacy.must("harness.send", harness.SendRequest{Session: id, Mode: "now", Text: "version one"}, nil)
	awaitPiKeystroke(t, "enter", piHash("version one"))
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(25 * time.Millisecond) {
		log, _ := os.ReadFile(filepath.Join(home, "log", "daemon.log"))
		if bytes.Count(log, []byte("could not retire workspace queues")) == 1 &&
			bytes.Count(log, []byte("retired workspace queues after retry")) == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("expected one retirement failure and one recovery in the daemon log")
		}
	}
	if err := lock.Close(); err != nil {
		t.Fatal(err)
	}

	restored, _ := killAndRecover(t, home)
	waitPiReceipt(restored, "old", "withdrawn")
	if r := readPiReceipt(t, restored, "old"); r.Reason != store.QueueLost || r.MessageID == "" {
		t.Fatal("missing withdrawal reason or message", r)
	}
	if r := sendPi(restored, "fresh", c, "queue", "fresh"); r.State != "accepted" {
		t.Fatal(r)
	}
	waitPiReceipt(restored, "fresh", "applied")
	if countPiKeystroke(t, "paste", piHash(text)) != 0 || countPiKeystroke(t, "enter", piHash(text)) != 0 {
		t.Fatal("legacy handback revived the retired queue")
	}
	checkPiFile(t, []string{"desk", "hold", "version one", "fresh"})
}
