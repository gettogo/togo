package session_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/hub"
	"github.com/gettogo/togo/helper/internal/panelock"
	"github.com/gettogo/togo/helper/internal/session"
	"github.com/gettogo/togo/helper/internal/wire"
)

// A harness relaunch meant for one start, refused because another start
// took its place, leaves that start as it was: the exit it reported while
// the relaunch waited stays, and the caller's mark never runs.
func TestARefusedRelaunchLeavesTheNextStartsExit(t *testing.T) {
	s := replyService(t)
	a, out := teeSession(t, s)
	swap, done := restoreBetween(t, s, a.ID)
	swap()
	b := done()
	waitPane(t, s, b.ID, "tee")
	h := hub.New(s, nil)
	h.SetStatus(b.ID, "working", nil)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, unlock, err := panelock.Acquire(ctx, b.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	marks := 0
	refused := make(chan error, 1)
	go func() {
		refused <- h.RelaunchWith(ctx, a.ID, a.Run, []string{"/usr/bin/tee", out}, func() func() {
			marks++
			return nil
		})
	}()
	for !panelock.Waiting(b.ID) {
		if ctx.Err() != nil {
			t.Fatal("the relaunch never waited for the pane")
		}
		time.Sleep(time.Millisecond)
	}
	h.SetExit(b.ID, wire.StatusFailed, &wire.SessionExit{Reason: wire.ExitReasonUsageLimit})
	unlock()
	if err := <-refused; !errors.Is(err, session.ErrNotFound) {
		t.Fatalf("relaunch of start %d: %v, want ErrNotFound", a.Run, err)
	}
	if status, exit := h.AgentStatus(b.ID); exit == nil || status != wire.StatusFailed {
		t.Fatalf("start %d lost its exit to a relaunch refused for start %d: status %q exit %v", b.Run, a.Run, status, exit)
	}
	if marks != 0 {
		t.Fatalf("the caller's mark ran %d times for a refused start", marks)
	}
}

// The two marks of a harness relaunch run under the pane once the start
// and the command were checked: the adapter's before the launch is
// prepared (its endpoint reads what the adapter noted), the hub's just
// before the respawn. A failure undoes what ran, last first, and only
// that; a nil undo is nothing to undo.
func TestRelaunchMarksRunInOrderAndUndoWhatRan(t *testing.T) {
	s := replyService(t)
	a, out := teeSession(t, s)
	var log []string
	old := session.EndpointArgs
	session.EndpointArgs = func(string, string, string) []string { log = append(log, "endpoint"); return nil }
	t.Cleanup(func() { session.EndpointArgs = old })
	mark := func(name string, undo bool) session.Mark {
		return func() func() {
			log = append(log, name)
			if !undo {
				return nil
			}
			return func() { log = append(log, "undo "+name) }
		}
	}
	ctx := context.Background()
	want := func(what string, expect ...string) {
		t.Helper()
		if strings.Join(log, ", ") != strings.Join(expect, ", ") {
			t.Fatalf("%s: %q, want %q", what, log, expect)
		}
		log = nil
	}
	if err := s.RelaunchWith(ctx, a.ID, a.Run, []string{"/bin/cat"}, mark("prepare", true), mark("respawn", true)); err == nil {
		t.Fatal("another program was restarted")
	}
	want("refused command")
	if err := s.RelaunchWith(ctx, a.ID, a.Run, []string{"/usr/bin/tee", out}, mark("prepare", true), mark("respawn", false)); err != nil {
		t.Fatal(err)
	}
	want("restart", "prepare", "endpoint", "respawn")
	waitPane(t, s, a.ID, "tee")
	session.OnChecked(s, func(op string) {
		if op == "relaunchWith" {
			killServer(t, s)
		}
	})
	defer session.OnChecked(s, nil)
	if err := s.RelaunchWith(ctx, a.ID, a.Run, []string{"/usr/bin/tee", out}, mark("prepare", true), mark("respawn", true)); err == nil {
		t.Fatal("a respawn on a server that is gone succeeded")
	}
	want("failed respawn", "prepare", "endpoint", "respawn", "undo respawn", "undo prepare")
}

// An adapter's mark with nothing to undo does not break the hub's undo
// when the respawn fails: the session keeps the exit it had.
func TestAFailedHarnessRelaunchKeepsTheExitWithANilUndo(t *testing.T) {
	s := replyService(t)
	a, out := teeSession(t, s)
	h := hub.New(s, nil)
	h.SetExit(a.ID, wire.StatusFailed, &wire.SessionExit{Reason: wire.ExitReasonUsageLimit})
	session.OnChecked(s, func(op string) {
		if op == "relaunchWith" {
			killServer(t, s)
		}
	})
	defer session.OnChecked(s, nil)
	err := h.RelaunchWith(context.Background(), a.ID, a.Run, []string{"/usr/bin/tee", out}, func() func() { return nil })
	if err == nil {
		t.Fatal("a respawn on a server that is gone succeeded")
	}
	if status, exit := h.AgentStatus(a.ID); exit == nil || status != wire.StatusFailed {
		t.Fatalf("a failed relaunch lost the exit: status %q exit %v", status, exit)
	}
}
