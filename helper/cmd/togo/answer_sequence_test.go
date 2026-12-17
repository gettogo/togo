package main

import (
	"reflect"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/wire"
)

func TestSeqAnswerThenStop(t *testing.T) {
	home, w, a, session := startSeqCodex(t)
	a.ask(t, w, session)
	conv, req := awaitAnswer(t, w, session)
	cursorA := w.follow("")
	b := dialWorkspace(t, home)
	cursorB := b.follow("")
	_, run := seqRun(t, b, session)

	// A answers; the agent takes it and holds its reply.
	cmd := answerFor(conv, req, "seq-ans")
	w.send(wire.MethodWorkspaceCommand, cmd)
	answered := false
	for deadline := time.Now().Add(15 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		if n, _, _ := a.counts(); n >= 1 {
			answered = true
			break
		}
	}
	if !answered {
		r, e := lookReceipt(t, w, "seq-ans")
		t.Fatalf("answer never reached the agent; receipt %s/%s error %v", r.State, r.Reason, e)
	}

	// B stops the run while the reply is held. The pane interrupt covers
	// pi, opencode and claude only: for a Codex run the Stop must come
	// back refused and say so, and nothing may reach the agent.
	// seqStopTruth pins that.
	stopCmd := seqStop(conv, run, "seq-stop")
	seqStopTruth(t, b, stopCmd)

	// A's connection drops before its receipt arrives; the daemon lives.
	w.c.Close()

	// Both clients come back on their old cursors.
	a2 := dialWorkspace(t, home)
	b2 := dialWorkspace(t, home)
	tailA := a2.follow(cursorA)
	tailB := b2.follow(cursorB)

	// Same command ids again: one stored receipt, read identically twice.
	reA := receipts(t, a2, "seq-ans", "seq-stop")
	reB := receipts(t, b2, "seq-ans", "seq-stop")
	if !reflect.DeepEqual(reA, reB) {
		t.Fatalf("clients read different receipts:\nA %s/%s %s/%s\nB %s/%s %s/%s",
			reA["seq-ans"].State, reA["seq-ans"].Reason, reA["seq-stop"].State, reA["seq-stop"].Reason,
			reB["seq-ans"].State, reB["seq-ans"].Reason, reB["seq-stop"].State, reB["seq-stop"].Reason)
	}
	if again := commandPi(a2, cmd); !reflect.DeepEqual(again, reA["seq-ans"]) {
		t.Fatalf("answer replay after reconnect: %s/%s, want %s/%s",
			again.State, again.Reason, reA["seq-ans"].State, reA["seq-ans"].Reason)
	}
	if again := commandPi(b2, stopCmd); !reflect.DeepEqual(again, reB["seq-stop"]) {
		t.Fatalf("stop replay after reconnect: %s/%s, want %s/%s",
			again.State, again.Reason, reB["seq-stop"].State, reB["seq-stop"].Reason)
	}

	// The agent lets go: resolved, idle, turn/completed. The run must
	// end and both clients must still read the same settled receipts.
	a.release(t)
	if !seqReleased(a2, session) {
		t.Fatal("the run never ended after the agent let go")
	}
	postA := receipts(t, a2, "seq-ans", "seq-stop")
	postB := receipts(t, b2, "seq-ans", "seq-stop")
	if !reflect.DeepEqual(postA, postB) {
		t.Fatalf("clients read different receipts after release:\nA %s/%s %s/%s\nB %s/%s %s/%s",
			postA["seq-ans"].State, postA["seq-ans"].Reason, postA["seq-stop"].State, postA["seq-stop"].Reason,
			postB["seq-ans"].State, postB["seq-ans"].Reason, postB["seq-stop"].State, postB["seq-stop"].Reason)
	}
	if postA["seq-ans"].State != "settled" || postA["seq-ans"].Reason != "closed_unknown" {
		t.Fatalf("answer receipt after release: %s/%s, want settled/closed_unknown",
			postA["seq-ans"].State, postA["seq-ans"].Reason)
	}
	if got := mentions(framesThrough(t, a2, tailA, "seq-ans"), "seq-ans"); got == "" {
		t.Fatal("A's continued stream never carried the answer receipt")
	}
	if got := mentions(framesThrough(t, b2, tailB, "seq-stop"), "seq-stop"); got == "" {
		t.Fatal("B's continued stream never carried the stop receipt")
	}

	// Counted at the agent: the answer exactly once, one interrupt, and
	// the daemon never died.
	replies, interrupts, resumes := a.counts()
	if replies != 1 {
		t.Errorf("answer reached the agent %d times, want exactly 1", replies)
	}
	if interrupts != 0 {
		t.Errorf("agent was interrupted %d times, want 0 (the Stop was refused here)", interrupts)
	}
	if resumes != 1 {
		t.Errorf("daemon rejoined the agent %d times, want 1 (it never died)", resumes)
	}
	t.Logf("order 1: answer receipt %s/%s, stop receipt %s/%s",
		reA["seq-ans"].State, reA["seq-ans"].Reason, reA["seq-stop"].State, reA["seq-stop"].Reason)
}

func TestSeqStopThenAnswer(t *testing.T) {
	home, w, a, session := startSeqCodex(t)
	a.ask(t, w, session)
	conv, req := awaitAnswer(t, w, session)
	cursorA := w.follow("")
	b := dialWorkspace(t, home)
	cursorB := b.follow("")
	_, run := seqRun(t, b, session)

	// B stops first, while the question still hangs open - and, as in
	// order 1, the Stop must say what really happened: refused here.
	stopCmd := seqStop(conv, run, "seq-stop")
	seqStopTruth(t, b, stopCmd)

	// A answers after the stop and drops before its receipt.
	cmd := answerFor(conv, req, "seq-ans")
	w.send(wire.MethodWorkspaceCommand, cmd)
	answered := false
	for deadline := time.Now().Add(15 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		if n, _, _ := a.counts(); n >= 1 {
			answered = true
			break
		}
	}
	if !answered {
		r, e := lookReceipt(t, w, "seq-ans")
		t.Fatalf("answer never reached the agent; receipt %s/%s error %v", r.State, r.Reason, e)
	}
	w.c.Close()

	a2 := dialWorkspace(t, home)
	b2 := dialWorkspace(t, home)
	tailA := a2.follow(cursorA)
	tailB := b2.follow(cursorB)

	reA := receipts(t, a2, "seq-ans", "seq-stop")
	reB := receipts(t, b2, "seq-ans", "seq-stop")
	if !reflect.DeepEqual(reA, reB) {
		t.Fatalf("clients read different receipts:\nA %s/%s %s/%s\nB %s/%s %s/%s",
			reA["seq-ans"].State, reA["seq-ans"].Reason, reA["seq-stop"].State, reA["seq-stop"].Reason,
			reB["seq-ans"].State, reB["seq-ans"].Reason, reB["seq-stop"].State, reB["seq-stop"].Reason)
	}
	if again := commandPi(a2, cmd); !reflect.DeepEqual(again, reA["seq-ans"]) {
		t.Fatalf("answer replay after reconnect: %s/%s, want %s/%s",
			again.State, again.Reason, reA["seq-ans"].State, reA["seq-ans"].Reason)
	}
	if again := commandPi(b2, stopCmd); !reflect.DeepEqual(again, reB["seq-stop"]) {
		t.Fatalf("stop replay after reconnect: %s/%s, want %s/%s",
			again.State, again.Reason, reB["seq-stop"].State, reB["seq-stop"].Reason)
	}

	a.release(t)
	if !seqReleased(a2, session) {
		t.Fatal("the run never ended after the agent let go")
	}
	postA := receipts(t, a2, "seq-ans", "seq-stop")
	postB := receipts(t, b2, "seq-ans", "seq-stop")
	if !reflect.DeepEqual(postA, postB) {
		t.Fatalf("clients read different receipts after release:\nA %s/%s %s/%s\nB %s/%s %s/%s",
			postA["seq-ans"].State, postA["seq-ans"].Reason, postA["seq-stop"].State, postA["seq-stop"].Reason,
			postB["seq-ans"].State, postB["seq-ans"].Reason, postB["seq-stop"].State, postB["seq-stop"].Reason)
	}
	if postA["seq-ans"].State != "settled" || postA["seq-ans"].Reason != "closed_unknown" {
		t.Fatalf("answer receipt after release: %s/%s, want settled/closed_unknown",
			postA["seq-ans"].State, postA["seq-ans"].Reason)
	}
	if got := mentions(framesThrough(t, a2, tailA, "seq-ans"), "seq-ans"); got == "" {
		t.Fatal("A's continued stream never carried the answer receipt")
	}
	if got := mentions(framesThrough(t, b2, tailB, "seq-stop"), "seq-stop"); got == "" {
		t.Fatal("B's continued stream never carried the stop receipt")
	}

	replies, interrupts, resumes := a.counts()
	if replies != 1 {
		t.Errorf("answer reached the agent %d times, want exactly 1", replies)
	}
	if interrupts != 0 {
		t.Errorf("agent was interrupted %d times, want 0 (the Stop was refused here)", interrupts)
	}
	if resumes != 1 {
		t.Errorf("daemon rejoined the agent %d times, want 1 (it never died)", resumes)
	}
	t.Logf("order 2: answer receipt %s/%s, stop receipt %s/%s",
		reA["seq-ans"].State, reA["seq-ans"].Reason, reA["seq-stop"].State, reA["seq-stop"].Reason)
}

// TestSeqTurnEndWithoutResolved is order 1's flow released without the
// resolved line: idle and turn/completed only. The finished turn closes
// the ask it leaves open, so the run does end and the answer receipt
// settles, exactly as in the with-resolved case.
func TestSeqTurnEndWithoutResolved(t *testing.T) {
	home, w, a, session := startSeqCodex(t)
	a.ask(t, w, session)
	conv, req := awaitAnswer(t, w, session)
	b := dialWorkspace(t, home)
	seqRun(t, b, session)

	// A answers; the agent takes it and holds its reply.
	cmd := answerFor(conv, req, "seq-ans")
	w.send(wire.MethodWorkspaceCommand, cmd)
	answered := false
	for deadline := time.Now().Add(15 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		if n, _, _ := a.counts(); n >= 1 {
			answered = true
			break
		}
	}
	if !answered {
		r, e := lookReceipt(t, w, "seq-ans")
		t.Fatalf("answer never reached the agent; receipt %s/%s error %v", r.State, r.Reason, e)
	}

	// The agent lets go without ever saying resolved: idle, then
	// turn/completed. The run must end and the answer receipt must
	// settle, like the with-resolved release.
	a.releaseNoResolved(t)
	if !seqReleased(w, session) {
		t.Fatal("the run never ended after the turn completed without a resolved")
	}
	postA := receipts(t, w, "seq-ans")
	postB := receipts(t, b, "seq-ans")
	if !reflect.DeepEqual(postA, postB) {
		t.Fatalf("clients read different receipts after release:\nA %s/%s\nB %s/%s",
			postA["seq-ans"].State, postA["seq-ans"].Reason,
			postB["seq-ans"].State, postB["seq-ans"].Reason)
	}
	if postA["seq-ans"].State != "settled" || postA["seq-ans"].Reason != "closed_unknown" {
		t.Fatalf("answer receipt after release: %s/%s, want settled/closed_unknown",
			postA["seq-ans"].State, postA["seq-ans"].Reason)
	}

	replies, interrupts, resumes := a.counts()
	if replies != 1 {
		t.Errorf("answer reached the agent %d times, want exactly 1", replies)
	}
	if interrupts != 0 {
		t.Errorf("agent was interrupted %d times, want 0", interrupts)
	}
	if resumes != 1 {
		t.Errorf("daemon rejoined the agent %d times, want 1 (it never died)", resumes)
	}
	t.Logf("order 3: answer receipt %s/%s",
		postA["seq-ans"].State, postA["seq-ans"].Reason)
}
