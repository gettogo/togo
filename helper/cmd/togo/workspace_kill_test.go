package main

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/wire"
	"github.com/gettogo/togo/helper/internal/wire/workspace"
	"github.com/gettogo/togo/helper/internal/workspace/store"
)

// Kill the live delivery daemon at each point of one prompt's trip to the
// stand-in Pi. Every kill fires on something observed - a line in the
// stand-in's .pi-events log, a receipt state read on another stream -
// never on a timer, and each case says which point it reached. The
// stand-in records every paste and Enter there (cmd/togo/testdata/pi),
// so "typed at most once" is counted from keystrokes, not from screens.
//
// The product's own bounds settle every case: the start-up recovery
// (internal/workspace/store/dispatch.go) marks a claim uncertain unless
// its dispatch reason already read "awaiting_agent", and a claim with
// that reason only waits on the transcript - never on a timer. So each
// case waits out 30 seconds of the restarted daemon's life before the
// last count of the keystroke log: longer than every real transition,
// short enough that a late second paste would land inside it.

// piHash is the stand-in's shorthand for a prompt in its events log.
func piHash(text string) string {
	sum := sha256.Sum256([]byte(text))
	return fmt.Sprintf("%x", sum[:6])
}

// countPiKeystroke counts "paste <hash>" or "enter <hash>" lines in the
// stand-in's log for one home (the test's HOME).
func countPiKeystroke(t *testing.T, kind, hash string) int {
	t.Helper()
	return countPiKeystrokeIn(t, os.Getenv("HOME"), kind, hash)
}

// countPiKeystrokeIn counts them in the log of the stand-in running in dir.
func countPiKeystrokeIn(t *testing.T, dir, kind, hash string) int {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, ".pi-events"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	n := 0
	for _, line := range strings.Split(string(data), "\n") {
		if line == kind+" "+hash {
			n++
		}
	}
	return n
}

// awaitPiKeystroke blocks until the stand-in has logged one event.
func awaitPiKeystroke(t *testing.T, kind, hash string) {
	t.Helper()
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if countPiKeystroke(t, kind, hash) > 0 {
			return
		}
	}
	t.Fatalf("the stand-in never logged %s for %s", kind, hash)
}

// touchPiRelease hands the stand-in the file that ends one of its holds.
func touchPiRelease(t *testing.T, name string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(os.Getenv("HOME"), name), nil, 0600); err != nil {
		t.Fatal(err)
	}
}

// SIGKILL the running daemon, wait for its lock to fall silent, start it
// again switched on and hand back a fresh workspace stream plus the
// instant the new daemon began, for the 30-second settle rule.
func killAndRecover(t *testing.T, home string) (*wsClient, time.Time) {
	t.Helper()
	if err := syscall.Kill(daemonPID(t, home), syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	waitDaemonGone(t, home)
	t0 := time.Now()
	runWorkspaceDaemon(t, home, true)
	awaitWorkspace(t, home)
	return dialWorkspace(t, home), t0
}

// settleKill waits out the rest of late of the new daemon's life, so a
// keystroke count taken after it is final. 30 seconds belong where a
// replayed paste is the danger - after a claim, before the proof, and in
// a new process; 3 seconds suffice where the daemon already answered.
func settleKill(t *testing.T, t0 time.Time, late time.Duration) {
	t.Helper()
	if d := time.Until(t0.Add(late)); d > 0 {
		time.Sleep(d)
	}
}

func readPiReceipt(t *testing.T, w *wsClient, id string) workspace.Receipt {
	t.Helper()
	var r workspace.Receipt
	w.must(wire.MethodWorkspaceRead, workspace.Read{View: "receipt", CommandID: id}, &r)
	return r
}

// awaitPiReason blocks until a receipt carries the dispatch reason, e.g.
// awaiting_agent: proof that the daemon committed its write step.
func awaitPiReason(t *testing.T, w *wsClient, id, reason string) {
	t.Helper()
	var last workspace.Receipt
	for deadline := time.Now().Add(15 * time.Second); time.Now().Before(deadline); time.Sleep(25 * time.Millisecond) {
		last = readPiReceipt(t, w, id)
		if last.Reason == reason {
			return
		}
		if last.State != "accepted" {
			break
		}
	}
	t.Fatalf("%s got %s/%s, want reason %s", id, last.State, last.Reason, reason)
}

// sendPi hands the daemon one send command and returns its receipt.
func sendPi(w *wsClient, id string, c *workspace.Conversation, mode, text string) workspace.Receipt {
	return commandPi(w, workspace.Command{Op: "send", CommandID: id, ConversationID: c.ID,
		Generation: c.Generation, Mode: mode, Content: &workspace.Content{Text: text}})
}

// startBusyPi builds a home whose Pi chat is mid-turn: the stand-in
// holds that turn open until the test touches .pi-turn.
func startBusyPi(t *testing.T) (string, *wsClient, *workspace.Conversation, string) {
	t.Helper()
	home := piHome(t)
	runWorkspaceDaemon(t, home, true)
	awaitWorkspace(t, home)
	w := dialWorkspace(t, home)
	var sess struct{ ID string }
	w.must("session.create", wire.SessionCreateParams{Agent: "pi", Cwd: os.Getenv("HOME"), Muted: true}, &sess)
	c, _ := piChat(w, false)
	if r := sendPi(w, "busy", c, "now", "hold"); r.State != "accepted" {
		t.Fatalf("hold send %+v", r)
	}
	waitPiReceipt(w, "busy", "applied")
	if _, run := piChat(w, true); run == nil {
		t.Fatal("no run started")
	}
	return home, w, c, sess.ID
}

// Case 1, queue mode: killed while the prompt still sat in the queue,
// before its claim could open. With a turn running the lane cannot claim
// at all - a claim rides with the write, and the write waits for the run
// (dispatch/lane.go) - so an empty keystroke log with the turn still
// open is the point itself, not a guess. Mode now has no state after
// acceptance and before the claim that stands outside the daemon: the
// claim commits in the same step that types the paste
// (engine/prompt_write.go), so now-mode is left out here and
// dispatch/cuts_test.go covers it inside.
func TestKillQueuedPromptBeforeItsClaimDeliversOnce(t *testing.T) {
	home, w, c, _ := startBusyPi(t)
	text := "queued across the crash"
	h := piHash(text)
	if r := sendPi(w, "k1", c, "queue", text); r.State != "accepted" {
		t.Fatalf("queue send %+v", r)
	}
	if n := countPiKeystroke(t, "paste", h); n != 0 {
		t.Fatalf("the queued prompt reached the terminal %d times before the kill", n)
	}
	w2, t0 := killAndRecover(t, home)
	// Same Pi process: the queue survives and stays accepted, unclaimed.
	waitPiReceipt(w2, "k1", "accepted")
	if _, run := piChat(w2, true); run == nil {
		t.Fatal("the held turn died with the daemon")
	}
	touchPiRelease(t, ".pi-turn")
	waitPiReceipt(w2, "k1", "applied")
	settleKill(t, t0, 3*time.Second)
	if n := countPiKeystroke(t, "paste", h); n != 1 {
		t.Fatalf("the prompt was pasted %d times, want once", n)
	}
	if n := countPiKeystroke(t, "enter", h); n != 1 {
		t.Fatalf("the prompt got %d Enters, want one", n)
	}
	if r := readPiReceipt(t, w2, "k1"); r.State != "applied" {
		t.Fatalf("the receipt moved to %s after the settle", r.State)
	}
	checkPiFile(t, []string{"desk", "hold", text})
}

// Case 2: killed after the claim, before Enter. The stand-in holds the
// paste without ever showing it taken, so the typist waits and the
// dispatch reason never leaves the accepted state. The claim was
// committed before any keystroke went to the pane (engine/prompt_write.go:
// claim lands before the typing), so this point is observed, not raced.
// After the restart the daemon cannot know whether its Enter landed: the
// receipt ends uncertain, the prompt is never pasted again and never
// entered, and releasing the paste afterwards changes nothing.
func TestKillAfterClaimBeforeEnterEndsUncertain(t *testing.T) {
	home := piHome(t)
	if err := os.WriteFile(filepath.Join(os.Getenv("HOME"), ".pi-test"), []byte("holdpaste"), 0600); err != nil {
		t.Fatal(err)
	}
	runWorkspaceDaemon(t, home, true)
	awaitWorkspace(t, home)
	w := dialWorkspace(t, home)
	var sess struct{ ID string }
	w.must("session.create", wire.SessionCreateParams{Agent: "pi", Cwd: os.Getenv("HOME"), Muted: true}, &sess)
	c, _ := piChat(w, false)
	text := "held paste at the crash"
	h := piHash(text)
	if r := sendPi(w, "k2", c, "now", text); r.State != "accepted" {
		t.Fatalf("send %+v", r)
	}
	awaitPiKeystroke(t, "paste", h)
	if n := countPiKeystroke(t, "enter", h); n != 0 {
		t.Fatalf("Enter landed %d times before the kill", n)
	}
	w2, t0 := killAndRecover(t, home)
	waitPiReceipt(w2, "k2", "uncertain")
	touchPiRelease(t, ".pi-paste")
	settleKill(t, t0, 30*time.Second)
	if n := countPiKeystroke(t, "paste", h); n != 1 {
		t.Fatalf("the prompt was pasted %d times, want the one held paste", n)
	}
	if n := countPiKeystroke(t, "enter", h); n != 0 {
		t.Fatalf("the daemon pressed Enter %d times for the claimed prompt, want none", n)
	}
	if r := readPiReceipt(t, w2, "k2"); r.State != "uncertain" || r.Reason == "" {
		t.Fatalf("the receipt reads %s/%s after the settle, want uncertain with a reason", r.State, r.Reason)
	}
	checkPiFile(t, []string{"desk"}) // nothing entered: no new user record
}

// Case 3: killed after Enter, before the proof. The stand-in logs the
// Enter and clears its input line, so the daemon's write step completes
// and the receipt reason becomes awaiting_agent; the user record itself
// stays out of the transcript until the test releases it.
//   - released after the restart, the claim (reason awaiting_agent)
//     resumes its evidence reader, the record lands, and the receipt
//     ends applied with the transcript as proof;
//   - never released, the claim has no proof to resume on, so the
//     start-up recovery marks it uncertain (store/dispatch.go: it may or
//     may not have been typed, and only evidence or the person can say).
//
// The two rounds kill at slightly different instants of the same point,
// each on an observed signal: round release kills when the receipt
// reason reads awaiting_agent; round cut kills on the Enter keystroke
// before that reason lands. Both log exactly one paste and one Enter.
func TestKillAfterEnterBeforeProofEndsAppliedOrUncertain(t *testing.T) {
	for _, release := range []bool{true, false} {
		name := "release"
		if !release {
			name = "cut"
		}
		t.Run(name, func(t *testing.T) {
			home := piHome(t)
			mode := "holdrecord"
			if !release {
				// The cut desk moves on with its own next question
				// once the released turn never opened.
				mode = "holdrecord movedon"
			}
			if err := os.WriteFile(filepath.Join(os.Getenv("HOME"), ".pi-test"), []byte(mode), 0600); err != nil {
				t.Fatal(err)
			}
			runWorkspaceDaemon(t, home, true)
			awaitWorkspace(t, home)
			w := dialWorkspace(t, home)
			var sess struct{ ID string }
			w.must("session.create", wire.SessionCreateParams{Agent: "pi", Cwd: os.Getenv("HOME"), Muted: true}, &sess)
			c, _ := piChat(w, false)
			text := fmt.Sprintf("held record %s", name)
			h := piHash(text)
			if r := sendPi(w, "k3", c, "now", text); r.State != "accepted" {
				t.Fatalf("send %+v", r)
			}
			if release {
				awaitPiReason(t, w, "k3", store.AwaitingAgent)
			} else {
				awaitPiKeystroke(t, "enter", h)
			}
			if n := countPiKeystroke(t, "paste", h); n != 1 {
				t.Fatalf("the prompt was pasted %d times before the kill, want once", n)
			}
			if r := readPiReceipt(t, w, "k3"); r.State != "accepted" {
				t.Fatalf("the receipt was already %s at the kill, want accepted", r.State)
			}
			w2, t0 := killAndRecover(t, home)
			if release {
				touchPiRelease(t, ".pi-record")
				waitPiReceipt(w2, "k3", "applied")
				checkPiFile(t, []string{"desk", text})
				settleKill(t, t0, 3*time.Second)
			} else {
				// The cut turn may still be replayed by the new
				// daemon: a late paste is the danger here. Whether
				// the kill beat the reason or not is decided by what
				// the receipt says after the restart, not guessed.
				cut := readPiReceipt(t, w2, "k3")
				switch cut.State {
				case "uncertain":
					// The kill landed first: the claim's outcome was
					// never decided.
					if cut.Reason == "" {
						t.Fatalf("the cut receipt is uncertain with no reason: %+v", cut)
					}
					checkPiFile(t, []string{"desk"})
					t.Logf("cut round reached the uncertain side")
				case "accepted":
					// The reason landed first: the desk wrote nothing,
					// so the claim waits for the desk to speak. It
					// moves on with another question and its answer,
					// which cannot be ours, and the claim ends
					// uncertain without a second send.
					if cut.Reason != store.AwaitingAgent {
						t.Fatalf("the accepted cut carries %q, want %s", cut.Reason, store.AwaitingAgent)
					}
					touchPiRelease(t, ".pi-record")
					waitPiReceipt(w2, "k3", "uncertain")
					moved := readPiReceipt(t, w2, "k3")
					if moved.Reason == "" {
						t.Fatalf("the abandoned cut carries no reason: %+v", moved)
					}
					checkPiFile(t, []string{"desk", "moved on without it"})
					t.Logf("cut round reached the accepted side, resolved by the moved-on turn")
				default:
					t.Fatalf("the cut receipt is %s (%s), want uncertain, or accepted with %s",
						cut.State, cut.Reason, store.AwaitingAgent)
				}
				settleKill(t, t0, 30*time.Second)
			}
			if n := countPiKeystroke(t, "paste", h); n != 1 {
				t.Fatalf("%d pastes after the restart, want the one held paste", n)
			}
			if n := countPiKeystroke(t, "enter", h); n != 1 {
				t.Fatalf("%d Enters after the restart, want the one that landed", n)
			}
		})
	}
}

// Case 4: killed after the proof landed. applied is seen on a second
// stream, so the write, the transcript record and the commit are all
// behind the kill; only the answer's delivery to stream A is in the
// air. The same command id after the restart replays the stored receipt
// - no second write, no re-proof, and the keystroke log does not move.
func TestKillAfterProofReplaysTheStoredReceipt(t *testing.T) {
	home := piHome(t)
	runWorkspaceDaemon(t, home, true)
	awaitWorkspace(t, home)
	w := dialWorkspace(t, home)
	b := dialWorkspace(t, home) // second stream: watches the receipt land
	var sess struct{ ID string }
	w.must("session.create", wire.SessionCreateParams{Agent: "pi", Cwd: os.Getenv("HOME"), Muted: true}, &sess)
	c, _ := piChat(w, false)
	text := "answered across the crash"
	h := piHash(text)
	if r := sendPi(w, "k4", c, "now", text); r.State != "accepted" {
		t.Fatalf("send %+v", r)
	}
	waitPiReceipt(b, "k4", "applied")
	first := readPiReceipt(t, b, "k4")
	w2, t0 := killAndRecover(t, home)
	again := sendPi(w2, "k4", c, "now", text)
	if again.State != first.State || again.Reason != first.Reason ||
		again.ConversationID != first.ConversationID || again.MessageID != first.MessageID {
		t.Fatalf("replay %+v differs from the stored receipt %+v", again, first)
	}
	settleKill(t, t0, 3*time.Second)
	if n := countPiKeystroke(t, "paste", h); n != 1 {
		t.Fatalf("the replay pasted again: %d pastes, want one", n)
	}
	if n := countPiKeystroke(t, "enter", h); n != 1 {
		t.Fatalf("the replay entered again: %d Enters, want one", n)
	}
	if r := readPiReceipt(t, w2, "k4"); r.State != "applied" {
		t.Fatalf("the replayed receipt reads %s, want applied", r.State)
	}
	checkPiFile(t, []string{"desk", text})
}

// Case 5: the same kill as case 3's release round with a follower
// attached the whole time. After the restart the follower returns at its
// old cursor - the store kept its epoch, so the daemon continues the
// stream; had it dropped the epoch, the reset path is what the follower
// must survive instead - and the prompt lands once, whole, with no gap
// the follower has to guess across.
func TestKillWhileFollowingDeliversThePromptOnceToTheFollower(t *testing.T) {
	home := piHome(t)
	if err := os.WriteFile(filepath.Join(os.Getenv("HOME"), ".pi-test"), []byte("holdrecord"), 0600); err != nil {
		t.Fatal(err)
	}
	runWorkspaceDaemon(t, home, true)
	awaitWorkspace(t, home)
	w := dialWorkspace(t, home)
	f := dialWorkspace(t, home)
	var sess struct{ ID string }
	w.must("session.create", wire.SessionCreateParams{Agent: "pi", Cwd: os.Getenv("HOME"), Muted: true}, &sess)
	c, _ := piChat(w, false)
	from := f.follow("")
	text := "crash while a follower reads"
	h := piHash(text)
	if r := sendPi(w, "k5", c, "now", text); r.State != "accepted" {
		t.Fatalf("send %+v", r)
	}
	awaitPiReason(t, w, "k5", store.AwaitingAgent)
	w2, t0 := killAndRecover(t, home)
	touchPiRelease(t, ".pi-record")
	waitPiReceipt(w2, "k5", "applied")
	// The follower's socket died with the daemon. It comes back on a new
	// stream at its old cursor: either the daemon continues from there or
	// it sends the follower a reset, and both are answered here.
	f2 := dialWorkspace(t, home)
	var res workspace.Follow
	f2.must(wire.MethodWorkspaceFollow, workspace.Follow{After: from}, &res)
	if res.After != from {
		t.Fatalf("the follow ack moved the follower's cursor: %q, want %q", res.After, from)
	}
	cursor := from
	seenReset := false
	deadline := time.Now().Add(15 * time.Second)
	for {
		if !time.Now().Before(deadline) {
			t.Fatal("the follower never received k5's receipt after the restart")
		}
		var raw []byte
		if len(f2.events) > 0 {
			raw, f2.events = f2.events[0], f2.events[1:]
		} else {
			var err error
			if raw, err = f2.frame(); err != nil {
				t.Fatalf("the follower stalled after %s: %v", cursor, err)
			}
		}
		var n struct{ Params json.RawMessage }
		if err := json.Unmarshal(raw, &n); err != nil {
			t.Fatalf("unreadable batch: %v", err)
		}
		// Only a reset excuses a new start, and it names its reason.
		// A hole in previous/cursor that is no declared reset is the
		// fault this test exists to catch, so it fails on the spot.
		var rst workspace.Reset
		if err := json.Unmarshal(n.Params, &rst); err == nil && rst.Reset != "" {
			seenReset = true
			break
		}
		var ev workspace.Event
		if err := json.Unmarshal(n.Params, &ev); err != nil {
			t.Fatalf("unreadable batch: %v", err)
		}
		if ev.Previous != cursor {
			t.Fatalf("the stream jumped from %s to %s without a declared reset", cursor, ev.Previous)
		}
		cursor = ev.Cursor
		if strings.Contains(string(raw), `"kind":"receipt","id":"k5"`) {
			break
		}
	}
	if seenReset {
		// The epoch was gone, so the follower restarts from the whole
		// snapshot - and the snapshot must actually be whole: the
		// conversation present and its turn closed, not a gap to guess.
		var page workspace.Page
		f2.must(wire.MethodWorkspaceRead, workspace.Read{View: "snapshot"}, &page)
		var conv *workspace.Conversation
		for _, it := range page.Items {
			if x, ok := it.(*workspace.Conversation); ok && x.ID == c.ID {
				conv = x
			}
		}
		if conv == nil {
			t.Fatal("the reset snapshot lost the followed conversation")
		}
		if conv.ActiveRunID != "" {
			t.Fatalf("the reset snapshot still shows the followed turn running: %+v", conv)
		}
	}
	settleKill(t, t0, 3*time.Second)
	if n := countPiKeystroke(t, "paste", h); n != 1 {
		t.Fatalf("the followed prompt was pasted %d times, want once", n)
	}
	if n := countPiKeystroke(t, "enter", h); n != 1 {
		t.Fatalf("the followed prompt got %d Enters, want one", n)
	}
	var page workspace.Page
	w2.must(wire.MethodWorkspaceRead, workspace.Read{View: "messages", ConversationID: c.ID, Direction: "after"}, &page)
	n := 0
	for _, it := range page.Items {
		if m, ok := it.(*workspace.Message); ok && m.Author == "user" {
			if (m.Item != nil && m.Item.User != nil && m.Item.User.Text == text) ||
				(m.Body != nil && *m.Body == text) {
				n++
			}
		}
	}
	if n != 1 {
		t.Fatalf("the prompt appears %d times in the conversation, want once", n)
	}
	checkPiFile(t, []string{"desk", text})
}

// Modes: a queued prompt survives a daemon restart only with the same
// Pi process. Kill the daemon and the pane together: the next daemon
// serves a new process, and the queue for the dead one is withdrawn with
// a reason and never pasted.
func TestQueuedPromptWithdrawnWhenAnotherProcessTakesTheChatAfterRestart(t *testing.T) {
	home, w, c, sid := startBusyPi(t)
	t.Cleanup(func() {
		if !t.Failed() {
			return
		}
		if data, err := os.ReadFile(filepath.Join(home, "log", "daemon.log")); err == nil {
			t.Logf("daemon log:\n%s", data)
		}
	})
	text := "queue for a new process"
	h := piHash(text)
	if r := sendPi(w, "k6", c, "queue", text); r.State != "accepted" {
		t.Fatalf("queue send %+v", r)
	}
	if n := countPiKeystroke(t, "paste", h); n != 0 {
		t.Fatalf("the queued prompt reached the terminal %d times before the kill", n)
	}
	if err := syscall.Kill(daemonPID(t, home), syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	waitDaemonGone(t, home)
	// Out with the whole server, as a crash would do: a pane killed
	// under a running server reads as closed on purpose and stops being
	// restorable. The next daemon's Pi is a different process.
	label := os.Getenv("TOGO_TMUX_LABEL")
	if label == "" {
		t.Fatal("no test tmux label: refusing to kill-server on someone's own tmux")
	}
	if out, err := exec.Command("tmux", "-L", label, "kill-server").CombinedOutput(); err != nil {
		t.Fatalf("kill the pane's server: %v %s", err, out)
	}
	t0 := time.Now()
	runWorkspaceDaemon(t, home, true)
	awaitWorkspace(t, home)
	w2 := dialWorkspace(t, home)
	// The same chat with another process: the restore relaunch continues
	// Pi on its own transcript, so the queued prompt faces a new process
	// holding the same conversation.
	own, _ := filepath.Glob(filepath.Join(os.Getenv("HOME"), ".pi/agent/sessions/*/*.jsonl"))
	if len(own) != 1 || os.WriteFile(filepath.Join(filepath.Dir(own[0]), "2099-01-01T00-00-00-000Z_neighbour.jsonl"), []byte("{}\n"), 0o600) != nil {
		t.Fatalf("one transcript, and a newer one beside it: %v", own)
	}
	w2.must(wire.MethodSessionRestore, wire.SessionRestoreParams{ID: sid, Resume: true}, &struct{}{})
	// The withdrawal comes from the same conversation: Pi relaunched on its own transcript.
	waitPiReceipt(w2, "k6", "withdrawn")
	argv, err := os.ReadFile(filepath.Join(os.Getenv("HOME"), ".pi-argv"))
	runs := strings.Split(strings.TrimSpace(string(argv)), "\n")
	if err != nil || len(runs) != 2 || !strings.Contains(runs[1], "--session ") || !strings.Contains(runs[1], filepath.Base(own[0])) {
		t.Fatalf("the Pi was not relaunched on its transcript %s: %v %s", own[0], err, argv)
	}
	_ = os.Remove(filepath.Join(filepath.Dir(own[0]), "2099-01-01T00-00-00-000Z_neighbour.jsonl"))
	settleKill(t, t0, 30*time.Second)
	if r := readPiReceipt(t, w2, "k6"); r.Reason == "" {
		t.Fatalf("the withdrawal carries no reason: %+v", r)
	}
	if n := countPiKeystroke(t, "paste", h); n != 0 {
		t.Fatalf("the withdrawn prompt reached the terminal %d times, want never", n)
	}
	checkPiFile(t, []string{"desk", "hold"})
}
