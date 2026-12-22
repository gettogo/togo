package main

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"reflect"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/daemon"
	"github.com/gettogo/togo/helper/internal/sockd"
	"github.com/gettogo/togo/helper/internal/wire"
	"github.com/gettogo/togo/helper/internal/wire/workspace"
	"github.com/gettogo/togo/helper/internal/workspace/store"
)

// One person has two machines. Each is a helper of its own here: a built
// daemon with its own home, socket, private tmux server and stand-in Pi,
// started with its own environment. Both use the same project name, the
// same text and the same command ids. Nothing meant for one may reach the
// other, and trouble on one never holds the other up. Keys are counted
// from the stand-ins' logs of every key they read (testdata/pi).

// Two clients do the same work under the same ids on both hosts, then swap
// addresses. Each host's receipts and stream name only its own records,
// and each agent gets the shared text exactly once.
func TestTwoHostsSwapClientsAndNothingCrossesOver(t *testing.T) {
	a, b := twoPiHosts(t, "", "")
	ca, convA, sessA := hostChat(t, a)
	cb, convB, sessB := hostChat(t, b)
	if convA.ProjectName == "" || convA.ProjectName != convB.ProjectName {
		t.Fatalf("project names %q and %q, want one shared name", convA.ProjectName, convB.ProjectName)
	}
	if ca.opened.HostID == cb.opened.HostID || convA.ID == convB.ID || sessA == sessB {
		t.Fatalf("the two hosts share ids: %+v %+v", ca.opened, cb.opened)
	}
	fa, fb := dialWorkspace(t, a.home), dialWorkspace(t, b.home)
	fromA, fromB := fa.follow(""), fb.follow("")
	const text, queued = "the same text on both hosts", "queued on both hosts"
	ids := []string{"d1", "s1", "h1", "s2", "st1"}
	// Both hosts take the same work at the same time: each holds a running
	// turn with a prompt queued behind it before either is stopped.
	begin := func(w *wsClient, conv *workspace.Conversation) *workspace.Run {
		draft(t, w, "d1", conv, "1", text)
		before := endedRun(w, conv.ID)
		if r := sendPi(w, "s1", conv, "now", text); r.State != "accepted" {
			t.Fatalf("send: %+v", r)
		}
		waitPiReceipt(w, "s1", "applied")
		// Applied says the prompt reached the agent, not that its turn is
		// over: a prompt sent now is refused while that turn still runs.
		waitTurnClosed(t, w, conv.ID, before)
		waitSendOpen(t, w, conv)
		run := holdTurn(t, w, conv, "h1")
		if r := sendPi(w, "s2", conv, "queue", queued); r.State != "accepted" {
			t.Fatalf("queue: %+v", r)
		}
		return run
	}
	halt := func(w *wsClient, conv *workspace.Conversation, run *workspace.Run) {
		stop := workspace.Command{Op: "stop", CommandID: "st1", ConversationID: conv.ID, Generation: conv.Generation, RunID: run.ID, RunRev: run.Rev}
		if r := commandPi(w, stop); r.State != "accepted" {
			t.Fatalf("stop: %+v", r)
		}
	}
	settle := func(w *wsClient) map[string]workspace.Receipt {
		waitPiReceipt(w, "st1", "applied")
		waitPiReceipt(w, "s2", "applied")
		return receipts(t, w, ids...)
	}
	runA := begin(ca, convA)
	runB := begin(cb, convB)
	for _, h := range []*piHost{a, b} {
		if n := keys(t, h, "paste", queued); n != 0 {
			t.Fatalf("host %s pasted the queued prompt %d times behind its running turn", h.name, n)
		}
	}
	if _, run := piChat(ca, true); run.ID != runA.ID {
		t.Fatalf("a's turn %s is no longer running while b's runs", runA.ID)
	}
	halt(ca, convA, runA)
	halt(cb, convB, runB)
	gotA, gotB := settle(ca), settle(cb)
	for _, id := range ids {
		if gotA[id].ConversationID != convA.ID || gotB[id].ConversationID != convB.ID {
			t.Errorf("%s names %s on a and %s on b", id, gotA[id].ConversationID, gotB[id].ConversationID)
		}
	}
	if gotA["st1"].RunID != runA.ID || gotB["st1"].RunID != runB.ID {
		t.Errorf("the stops name runs %s and %s, want %s and %s", gotA["st1"].RunID, gotB["st1"].RunID, runA.ID, runB.ID)
	}
	// The clients swap: each reads the same ids from the other host and
	// finds that host's own receipts, unchanged.
	hostA, hostB := ca.opened, cb.opened
	ca, cb = dialWorkspace(t, b.home), dialWorkspace(t, a.home)
	if got := receipts(t, ca, ids...); !sameReceipts(got, gotB) {
		t.Errorf("after the swap b answers %+v, want its own %+v", got, gotB)
	}
	if got := receipts(t, cb, ids...); !sameReceipts(got, gotA) {
		t.Errorf("after the swap a answers %+v, want its own %+v", got, gotA)
	}
	// The same command again on the new host is its own command replayed:
	// no second paste.
	if r := sendPi(ca, "s1", convB, "now", text); r != gotB["s1"] {
		t.Errorf("s1 replayed on b as %+v, want %+v", r, gotB["s1"])
	}
	if r := sendPi(cb, "s1", convA, "now", text); r != gotA["s1"] {
		t.Errorf("s1 replayed on a as %+v, want %+v", r, gotA["s1"])
	}
	draft(t, ca, "d2", convB, "2", text)
	draft(t, cb, "d2", convA, "2", text)
	streamA, streamB := framesThrough(t, fa, fromA, "d2"), framesThrough(t, fb, fromB, "d2")
	if id := mentions(streamA, convA.ID, runA.ID); id == "" {
		t.Error("a's stream carries none of its own records: the check below proves nothing")
	}
	if id := mentions(streamA, convB.ID, runB.ID, sessB, hostB.HostID, hostB.Epoch); id != "" {
		t.Errorf("a's stream carries b's %s", id)
	}
	if id := mentions(streamB, convA.ID, runA.ID, sessA, hostA.HostID, hostA.Epoch); id != "" {
		t.Errorf("b's stream carries a's %s", id)
	}
	for _, h := range []*piHost{a, b} {
		for _, k := range []struct {
			kind, text string
		}{{"paste", text}, {"enter", text}, {"paste", "hold"}, {"stop", ""}, {"paste", queued}, {"enter", queued}} {
			if n := keys(t, h, k.kind, k.text); n != 1 {
				t.Errorf("host %s: %d %s of %q, want 1", h.name, n, k.kind, k.text)
			}
		}
	}
	if la, lb := keyLog(t, a), keyLog(t, b); la != lb {
		t.Errorf("the same work typed differently:\na %s\nb %s", la, lb)
	}
}

// waitSendOpen waits until the host's own check lets a "now" send through.
// The host lets go of an applied prompt a moment after its receipt says so,
// and refuses a "now" send as busy until then; neither the receipt nor the
// snapshot shows it. The check judges whether the agent is busy before it
// reads the text, so a text it never takes asks it with nothing to type.
func waitSendOpen(t *testing.T, w *wsClient, conv *workspace.Conversation) {
	t.Helper()
	const busy = "The agent is busy. Wait for it to finish or queue the prompt."
	var r workspace.Receipt
	deadline := time.Now().Add(15 * time.Second)
	for i := 0; time.Now().Before(deadline); i++ {
		r = sendPi(w, fmt.Sprintf("open%d", i), conv, "now", "never typed\x01")
		switch {
		case r.State == "refused" && r.Reason == "Enter a prompt without control characters.":
			return
		case r.State != "refused" || r.Reason != busy:
			t.Fatalf("asking whether a send may go: %+v", r)
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("%s stayed busy after its turn ended: %+v", conv.ID, r)
}

func sameReceipts(a, b map[string]workspace.Receipt) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

// Access to a goes away with a prompt still queued there: its daemon is
// killed and its socket removed. b knows nothing of the queued command;
// sent again to b under the same id it lands once there and never on a.
func TestRevokedHostLeavesItsQueuedPromptBehind(t *testing.T) {
	a, b := twoPiHosts(t, "", "")
	ca, convA, _ := hostChat(t, a)
	_, convB, _ := hostChat(t, b)
	const queued = "queued before access went away"
	holdTurn(t, ca, convA, "h1")
	if r := sendPi(ca, "s2", convA, "queue", queued); r.State != "accepted" {
		t.Fatalf("queue on a: %+v", r)
	}
	if n := keys(t, a, "paste", queued); n != 0 {
		t.Fatalf("the queued prompt reached a's agent %d times behind a running turn", n)
	}
	keysA := keyLog(t, a)
	killHost(t, a, false)
	if err := os.Remove(daemon.SocketPath(a.home)); err != nil {
		t.Fatal(err)
	}
	if c, err := sockd.Dial(context.Background(), daemon.SocketPath(a.home)); err == nil {
		c.Close()
		t.Fatal("the revoked host still answers")
	}
	c := dialWorkspace(t, b.home)
	noReceipt(t, c, "b", "h1", "s2")
	if r := sendPi(c, "s2", convB, "queue", queued); r.State != "accepted" {
		t.Fatalf("s2 sent again on b: %+v", r)
	}
	waitPiReceipt(c, "s2", "applied")
	if r := readPiReceipt(t, c, "s2"); r.ConversationID != convB.ID {
		t.Errorf("b's s2 names %s, want %s", r.ConversationID, convB.ID)
	}
	if p, e := keys(t, b, "paste", queued), keys(t, b, "enter", queued); p != 1 || e != 1 {
		t.Errorf("b's agent got the prompt in %d pastes and %d Enters, want 1 and 1", p, e)
	}
	// a's agent still runs, holding its turn; nothing reached it.
	hostTmux(t, a, "list-panes", "-a")
	time.Sleep(2 * time.Second)
	if got := keyLog(t, a); got != keysA {
		t.Errorf("a's agent got keys after access went away:\n%s", got[len(keysA):])
	}
}

// a is killed, with its agent, in the middle of a send: the prompt was
// pasted and entered but its record not yet written. Meanwhile b drafts,
// streams and stops without delay. When a comes back its command answers
// under its old id, was typed once and is never typed again by itself,
// and a command with a's old generation is refused.
func TestKillingOneHostMidSendNeverDelaysTheOther(t *testing.T) {
	a, b := twoPiHosts(t, "holdrecord", "")
	ca, convA, sessA := hostChat(t, a)
	cb, convB, _ := hostChat(t, b)
	runB := holdTurn(t, cb, convB, "h1")
	fb := dialWorkspace(t, b.home)
	from := fb.follow("")
	const text = "killed in the middle of a send"
	if r := sendPi(ca, "k1", convA, "now", text); r.State != "accepted" {
		t.Fatalf("send on a: %+v", r)
	}
	awaitPiReason(t, ca, "k1", store.AwaitingAgent)
	killHost(t, a, true)

	start := time.Now()
	draft(t, cb, "d1", convB, "1", "drafted while a is down")
	from = fb.until(from, "d1")
	stop := workspace.Command{Op: "stop", CommandID: "st1", ConversationID: convB.ID, Generation: convB.Generation, RunID: runB.ID, RunRev: runB.Rev}
	if r := commandPi(cb, stop); r.State != "accepted" {
		t.Fatalf("stop on b: %+v", r)
	}
	fb.until(from, "st1")
	waitPiReceipt(cb, "st1", "applied")
	took := time.Since(start)
	t.Logf("b drafted, streamed and stopped in %v while a was down", took)
	// Each step takes well under a second; ten covers a slow machine
	// with the race detector, while a wait on a's timeouts would not fit.
	if took > 10*time.Second {
		t.Errorf("b took %v while a was down", took)
	}
	if n := keys(t, b, "stop", ""); n != 1 {
		t.Errorf("b's agent got %d Stops, want 1", n)
	}
	noReceipt(t, cb, "b", "k1", "k2")
	keysB := keyLog(t, b)

	startPiHost(t, a)
	ca = dialWorkspace(t, a.home)
	ca.must(wire.MethodSessionRestore, wire.SessionRestoreParams{ID: sessA, Resume: true}, &struct{}{})
	now, _ := piChat(ca, false)
	for deadline := time.Now().Add(20 * time.Second); now.Generation == convA.Generation && time.Now().Before(deadline); time.Sleep(200 * time.Millisecond) {
		now, _ = piChat(ca, false)
	}
	if now.ID != convA.ID || now.Generation == convA.Generation {
		t.Fatalf("a came back as %s/%s, want %s with a new generation", now.ID, now.Generation, convA.ID)
	}
	k1 := settledReceipt(t, ca, "k1")
	// a has recovered: the watch for a replay starts only now, so a slow
	// restore cannot use it up.
	back := time.Now()
	if k1.State != "uncertain" || k1.Reason == "" || k1.ConversationID != convA.ID {
		t.Errorf("k1 after a came back: %+v, want uncertain with a reason", k1)
	}
	if r := sendPi(ca, "k1", convA, "now", text); r != k1 {
		t.Errorf("k1 sent again answers %+v, want its receipt %+v", r, k1)
	}
	if r := sendPi(ca, "k2", convA, "now", "with the old generation"); r.State != "refused" || r.Reason != "generation_changed" {
		t.Errorf("a command with a's old generation: %+v", r)
	}
	// Late enough that a replay of the claim would have shown.
	time.Sleep(time.Until(back.Add(15 * time.Second)))
	if r := readPiReceipt(t, ca, "k1"); r != k1 {
		t.Errorf("k1 moved on by itself to %+v", r)
	}
	if p, e := keys(t, a, "paste", text), keys(t, a, "enter", text); p != 1 || e != 1 {
		t.Errorf("a's agent got the prompt in %d pastes and %d Enters, want the one of each before the kill", p, e)
	}
	if n := keys(t, a, "paste", "with the old generation"); n != 0 {
		t.Errorf("the old generation's prompt was pasted %d times", n)
	}
	// b, all along, has none of a's commands and its agent got nothing more.
	noReceipt(t, cb, "b", "k1", "k2")
	if got := keyLog(t, b); got != keysB {
		t.Errorf("b's agent got keys while a went down and came back:\n%s", got[len(keysB):])
	}
	// Over b's whole log, from before a's send: no paste or Enter of
	// either of a's texts ever reached b's agent.
	for _, s := range []string{text, "with the old generation"} {
		if p, e := keys(t, b, "paste", s), keys(t, b, "enter", s); p != 0 || e != 0 {
			t.Errorf("b's agent got a's %q in %d pastes and %d Enters", s, p, e)
		}
	}
}

// settledReceipt waits until the command's receipt leaves accepted.
func settledReceipt(t *testing.T, w *wsClient, id string) workspace.Receipt {
	t.Helper()
	var r workspace.Receipt
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		if r = readPiReceipt(t, w, id); r.State != "accepted" {
			return r
		}
	}
	t.Fatalf("%s stayed accepted: %+v", id, r)
	return r
}

// A wrong client sends to b with a's real ids: its conversation, active
// run, open request and commands. Both hosts have the same question open.
// Every command is refused with its exact reason, no receipt on either
// host changes, no key of any kind reaches either agent and neither
// question is answered. A command id b already uses is refused as reused.
// Then each host's own answer lands once, on that host alone.
func TestWrongClientIsRefusedOnTheOtherHost(t *testing.T) {
	a, b := twoPiHosts(t, "", "")
	ca, convA, _ := hostChat(t, a)
	cb, convB, _ := hostChat(t, b)
	runA := holdTurn(t, ca, convA, "h1")
	runB := holdTurn(t, cb, convB, "h1")
	oc, ocRun, req := openRequest(t, ca, a)
	ocB, ocRunB, reqB := openRequest(t, cb, b)
	if req.ID == reqB.ID || ocRun.ID == ocRunB.ID || oc.ID == ocB.ID {
		t.Fatalf("both hosts name their questions alike: %+v %+v", req, reqB)
	}
	recA, recB := receipts(t, ca, "h1", "ask1"), receipts(t, cb, "h1", "ask1")
	keysA, keysB, answersA, answersB := keyLog(t, a), keyLog(t, b), answerFiles(t, a), answerFiles(t, b)
	if keysA == "" || keysB == "" || answersA == "" || answersB == "" {
		t.Fatal("a log to compare is empty")
	}

	wrong := dialWorkspace(t, b.home)
	text := "from the wrong client"
	content := &workspace.Content{Text: text}
	for _, c := range []struct {
		want string
		cmd  workspace.Command
	}{
		{"not_found", workspace.Command{CommandID: "w1", Op: "send", ConversationID: convA.ID, Generation: convA.Generation, Mode: "now", Content: content}},
		{"not_found", workspace.Command{CommandID: "w2", Op: "send", ConversationID: convA.ID, Generation: convA.Generation, Mode: "queue", Content: content}},
		{"not_found", workspace.Command{CommandID: "w3", Op: "stop", ConversationID: convA.ID, Generation: convA.Generation, RunID: runA.ID, RunRev: runA.Rev}},
		{"not_found", workspace.Command{CommandID: "w4", Op: "answer", ConversationID: oc.ID, Generation: oc.Generation, RunID: req.RunID, RequestID: req.ID, RequestRev: req.Rev, ChoiceID: req.Choices[0].ID}},
		{"not_found", workspace.Command{CommandID: "w5", Op: "delivery.resolve", ConversationID: convA.ID, Generation: convA.Generation, OriginalCommandID: "ask1", ReceiptRev: recA["ask1"].Rev, Decision: "send_again"}},
		{"not_found", workspace.Command{CommandID: "w6", Op: "draft.put", ConversationID: convA.ID, Generation: convA.Generation, DraftRev: "1", Text: &text}},
		// b's own conversation with a's generation, run and request.
		{"generation_changed", workspace.Command{CommandID: "w7", Op: "send", ConversationID: convB.ID, Generation: convA.Generation, Mode: "now", Content: content}},
		{"not_found", workspace.Command{CommandID: "w8", Op: "stop", ConversationID: convB.ID, Generation: convB.Generation, RunID: runA.ID, RunRev: runA.Rev}},
		{"not_found", workspace.Command{CommandID: "w9", Op: "answer", ConversationID: convB.ID, Generation: convB.Generation, RunID: req.RunID, RequestID: req.ID, RequestRev: req.Rev, ChoiceID: req.Choices[0].ID}},
		// b's own asking conversation, generation and run, which have a
		// question open, with a's request and choice.
		{"not_found", workspace.Command{CommandID: "w10", Op: "answer", ConversationID: ocB.ID, Generation: ocB.Generation, RunID: reqB.RunID, RequestID: req.ID, RequestRev: req.Rev, ChoiceID: req.Choices[0].ID}},
	} {
		if r := commandPi(wrong, c.cmd); r.State != "refused" || r.Reason != c.want {
			t.Errorf("%s %s: %+v, want refused with %s", c.cmd.CommandID, c.cmd.Op, r, c.want)
		}
	}
	// h1 is b's own command: the wrong client's command under that id is
	// refused as reused, and b's h1 stays as it was.
	raw := wrong.reply(wrong.send(wire.MethodWorkspaceCommand, workspace.Command{CommandID: "h1", Op: "send",
		ConversationID: convA.ID, Generation: convA.Generation, Mode: "now", Content: content}))
	if !bytes.Contains(raw, []byte(`"code":-32006`)) || !bytes.Contains(raw, []byte(`command_id_reused`)) {
		t.Errorf("a reused id: %s", raw)
	}

	time.Sleep(2 * time.Second)
	if got := receipts(t, ca, "h1", "ask1"); !sameReceipts(got, recA) {
		t.Errorf("a's receipts moved: %+v, want %+v", got, recA)
	}
	if got := receipts(t, cb, "h1", "ask1"); !sameReceipts(got, recB) {
		t.Errorf("b's receipts moved: %+v, want %+v", got, recB)
	}
	if got := keyLog(t, a); got != keysA {
		t.Errorf("a's agent got keys:\n%s", got[len(keysA):])
	}
	if got := keyLog(t, b); got != keysB {
		t.Errorf("b's agent got keys:\n%s", got[len(keysB):])
	}
	if got := answerFiles(t, a); got != answersA {
		t.Error("a's OpenCode was answered")
	}
	if got := answerFiles(t, b); got != answersB {
		t.Error("b's OpenCode was answered")
	}
	if got := requestNow(cb, reqB.ID); !reflect.DeepEqual(got, reqB) {
		t.Errorf("b's question moved: %+v, want %+v", got, reqB)
	}
	// The run and the requests the wrong commands named are still open, and
	// the counters do see a real Stop and a real answer.
	if _, run := piChat(cb, true); run.ID != runB.ID {
		t.Errorf("b's run %s is gone", runB.ID)
	}
	stop := workspace.Command{Op: "stop", CommandID: "st1", ConversationID: convB.ID, Generation: convB.Generation, RunID: runB.ID, RunRev: runB.Rev}
	if r := commandPi(cb, stop); r.State != "accepted" {
		t.Fatalf("b's own stop: %+v", r)
	}
	waitPiReceipt(cb, "st1", "applied")
	if n := keys(t, b, "stop", ""); n != 1 {
		t.Errorf("b's own Stop reached its agent %d times, want 1", n)
	}
	// a's own answer picks another choice than b's and the wrong one, so a
	// swapped or late delivery shows in the label each agent took.
	if len(req.Choices) < 2 || req.Choices[1].Label == reqB.Choices[0].Label {
		t.Fatalf("a's question offers no second, different choice: %+v", req.Choices)
	}
	answer := func(w *wsClient, conv *workspace.Conversation, r *workspace.Request, choice workspace.Choice) {
		cmd := workspace.Command{Op: "answer", CommandID: "an1", ConversationID: conv.ID, Generation: conv.Generation, RunID: r.RunID, RequestID: r.ID, RequestRev: r.Rev, ChoiceID: choice.ID}
		if got := commandPi(w, cmd); got.State != "accepted" && got.State != "applied" {
			t.Fatalf("own answer: %+v", got)
		}
		waitPiReceipt(w, "an1", "applied")
	}
	answer(cb, ocB, reqB, reqB.Choices[0])
	if got := awaitAnswers(t, b, 1); got[0].Answer != reqB.Choices[0].Label {
		t.Errorf("b's OpenCode took %+v, want %q", got[0], reqB.Choices[0].Label)
	}
	if got := answerFiles(t, a); got != answersA {
		t.Error("b's own answer reached a's OpenCode")
	}
	answer(ca, oc, req, req.Choices[1])
	if got := awaitAnswers(t, a, 1); got[0].Answer != req.Choices[1].Label {
		t.Errorf("a's OpenCode took %+v, want %q", got[0], req.Choices[1].Label)
	}
	// Late enough for a second delivery of either answer, or for the
	// wrongly addressed queued prompt to drain behind b's ended turn.
	time.Sleep(2 * time.Second)
	if got := answersTaken(t, b); len(got) != 1 || got[0].Answer != reqB.Choices[0].Label {
		t.Errorf("b's OpenCode took %+v, want only %q", got, reqB.Choices[0].Label)
	}
	if got := answersTaken(t, a); len(got) != 1 || got[0].Answer != req.Choices[1].Label {
		t.Errorf("a's OpenCode took %+v, want only %q", got, req.Choices[1].Label)
	}
	for _, h := range []*piHost{a, b} {
		if p, e := keys(t, h, "paste", text), keys(t, h, "enter", text); p != 0 || e != 0 {
			t.Errorf("host %s's Pi got the wrong client's prompt in %d pastes and %d Enters", h.name, p, e)
		}
	}
}
