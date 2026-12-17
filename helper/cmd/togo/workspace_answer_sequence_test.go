package main

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/gettogo/togo/helper/internal/harness/sessiongen"
	"github.com/gettogo/togo/helper/internal/wire"
	"github.com/gettogo/togo/helper/internal/wire/workspace"
)

// The test owns this Codex app-server fake so it counts, outside the
// daemon, every reply to its ask, every turn/interrupt and every
// thread/resume. A counter inside the daemon would die with the daemon;
// these do not.

type seqCodex struct {
	cwd        string
	at         time.Time
	mu         sync.Mutex
	replies    []seqCodexReply
	interrupts int
	resumes    int
	joined     *websocket.Conn
}

type seqCodexReply struct {
	ID     json.RawMessage
	Method string
	Params struct {
		ThreadID string `json:"threadId"`
		TurnID   string `json:"turnId"`
	}
	Result json.RawMessage
	Error  json.RawMessage
}

const seqAnswerThread = "019b0123-0000-7000-8000-001122334455"

func (a *seqCodex) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	ws, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer ws.CloseNow()
	ctx := r.Context()
	const thread = seqAnswerThread
	for {
		var msg seqCodexReply
		if wsjson.Read(ctx, ws, &msg) != nil {
			return
		}
		if msg.Method == "" {
			a.mu.Lock()
			a.replies = append(a.replies, msg)
			a.mu.Unlock()
			continue
		}
		if len(msg.ID) == 0 {
			continue
		}
		var result any = map[string]any{}
		switch msg.Method {
		case "account/rateLimits/read":
			result = sessiongen.CodexRateLimits(20, 5, a.at.Add(5*time.Hour))
		case "thread/loaded/list":
			result = map[string]any{"data": []string{thread}}
		case "thread/resume":
			if msg.Params.ThreadID != thread {
				return
			}
			th := sessiongen.CodexThread(thread, "", "", "", a.cwd, sessiongen.CodexModel, sessiongen.CodexEffort, a.at)
			turn := sessiongen.CodexTurn("turn-1", "inProgress", a.at, nil, nil)
			turn["items"] = []any{sessiongen.CodexUserMessage("user-1", "pick a direction")}
			th["turns"] = []any{turn}
			th["status"] = map[string]any{"type": "active", "activeFlags": []any{}}
			result = map[string]any{"thread": th, "model": sessiongen.CodexModel, "cwd": a.cwd, "reasoningEffort": sessiongen.CodexEffort, "approvalPolicy": sessiongen.CodexPolicy}
		case "turn/interrupt":
			a.mu.Lock()
			a.interrupts++
			a.mu.Unlock()
			result = map[string]any{}
		case "model/list", "thread/list":
			result = map[string]any{"data": []any{}}
		}
		if wsjson.Write(ctx, ws, map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": result}) != nil {
			return
		}
		if msg.Method == "thread/resume" {
			// A resumed live turn arrives as turn/started then the
			// active status, the way the recorder emits a fresh turn.
			started := sessiongen.CodexTurnStarted(thread,
				sessiongen.CodexTurn("turn-1", "inProgress", a.at, nil, nil))
			started["jsonrpc"] = "2.0"
			if wsjson.Write(ctx, ws, started) != nil {
				return
			}
			event := sessiongen.CodexStatus(thread, "active")
			event["jsonrpc"] = "2.0"
			if wsjson.Write(ctx, ws, event) != nil {
				return
			}
			a.mu.Lock()
			a.joined = ws
			a.resumes++
			a.mu.Unlock()
		}
	}
}

// ask raises the waiting question on the live connection and keeps it
// pending: the daemon's answer arrives as a response frame, which the
// counters above record.
func (a *seqCodex) ask(t *testing.T, w *wsClient, session string) {
	t.Helper()
	lookUntil(w, 15*time.Second, "active Codex turn", func(s seen) bool {
		c := s.convs[session]
		a.mu.Lock()
		defer a.mu.Unlock()
		return c != nil && c.Availability == "online" && c.ActiveRunID != "" && c.LatestMessageID != "" && a.joined != nil
	})
	a.mu.Lock()
	ws := a.joined
	a.mu.Unlock()
	event := sessiongen.CodexAsk(73, seqAnswerThread, "turn-1", "ask-1", "direction", "Direction", "Which way?", "East", "West")
	event["jsonrpc"] = "2.0"
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := wsjson.Write(ctx, ws, event); err != nil {
		t.Fatal(err)
	}
}

func (a *seqCodex) counts() (replies, interrupts, resumes int) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.replies), a.interrupts, a.resumes
}

// release lets go of the held reply: the turn completes on the live
// connection, which is all a Codex turn's end is. The daemon reads the
// end and closes its run the way it does after any completed turn.
func (a *seqCodex) release(t *testing.T) {
	t.Helper()
	a.mu.Lock()
	ws := a.joined
	a.mu.Unlock()
	if ws == nil {
		t.Fatal("no live connection to complete the turn on")
	}
	now := time.Now()
	// Letting go is the recorder's own order: the ask is resolved once
	// the answer is taken (appserver-0167.jsonl:19), the thread goes
	// idle, the turn completes. Without the resolved line a taken
	// question stays open and the conversation stays busy after the turn.
	resolved := sessiongen.CodexResolved(seqAnswerThread, 73)
	resolved["jsonrpc"] = "2.0"
	idle := sessiongen.CodexStatus(seqAnswerThread, "idle")
	idle["jsonrpc"] = "2.0"
	event := sessiongen.CodexTurnCompleted(seqAnswerThread,
		sessiongen.CodexTurn("turn-1", "completed", a.at, &now, nil))
	event["jsonrpc"] = "2.0"
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := wsjson.Write(ctx, ws, resolved); err != nil {
		t.Fatal(err)
	}
	if err := wsjson.Write(ctx, ws, idle); err != nil {
		t.Fatal(err)
	}
	if err := wsjson.Write(ctx, ws, event); err != nil {
		t.Fatal(err)
	}
}

// releaseNoResolved lets go of the held reply without the resolved line:
// idle and turn/completed only, the crash-shaped or server-shaped end a
// real Codex can leave. The finished turn must close the ask it leaves
// open, so the run ends and the answer receipt settles.
func (a *seqCodex) releaseNoResolved(t *testing.T) {
	t.Helper()
	a.mu.Lock()
	ws := a.joined
	a.mu.Unlock()
	if ws == nil {
		t.Fatal("no live connection to complete the turn on")
	}
	now := time.Now()
	idle := sessiongen.CodexStatus(seqAnswerThread, "idle")
	idle["jsonrpc"] = "2.0"
	event := sessiongen.CodexTurnCompleted(seqAnswerThread,
		sessiongen.CodexTurn("turn-1", "completed", a.at, &now, nil))
	event["jsonrpc"] = "2.0"
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := wsjson.Write(ctx, ws, idle); err != nil {
		t.Fatal(err)
	}
	if err := wsjson.Write(ctx, ws, event); err != nil {
		t.Fatal(err)
	}
}

// seqRun reads the live run out of a snapshot the way piChat does, for
// a Codex conversation: the Run item that matches ActiveRunID.
func seqRun(t *testing.T, w *wsClient, session string) (*workspace.Conversation, *workspace.Run) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(150 * time.Millisecond) {
		s := look(w)
		c := s.convs[session]
		if c == nil || c.Availability != "online" || c.ActiveRunID == "" {
			continue
		}
		var page workspace.Page
		w.must(wire.MethodWorkspaceRead, workspace.Read{View: "snapshot"}, &page)
		for _, it := range page.Items {
			if r, ok := it.(*workspace.Run); ok && r.ID == c.ActiveRunID && r.ConversationID == c.ID {
				return c, r
			}
		}
	}
	t.Fatal("no active run on the Codex conversation")
	return nil, nil
}

// seqReleased reports whether the released turn's end reached the
// workspace. The run lands on the resolved line when it comes first;
// a turn that ends without it closes its own open ask, which lands the
// run the same way.
func seqReleased(w *wsClient, session string) bool {
	for range 12 {
		s := look(w)
		if c := s.convs[session]; c != nil && c.ActiveRunID == "" {
			return true
		}
		time.Sleep(250 * time.Millisecond)
	}
	return false
}

// seqStop is the Stop command over the run read from the snapshot.
func seqStop(conv *workspace.Conversation, run *workspace.Run, id string) workspace.Command {
	return workspace.Command{Op: "stop", CommandID: id, ConversationID: conv.ID,
		Generation: conv.Generation, RunID: run.ID, RunRev: run.Rev}
}

// seqStopTruth pins what a Stop over a live Codex run really is: the
// pane interrupt covers pi, opencode and claude (engine
// prompt_interrupt.go), so the workspace admits the command, refuses it
// with its reason, and sends nothing to the agent. A Stop that claimed
// "applied" while the agent counted no interrupt would lie; this is the
// honest receipt, and it must stay the same for both clients after a
// reconnect.
func seqStopTruth(t *testing.T, w *wsClient, cmd workspace.Command) {
	t.Helper()
	r := commandPi(w, cmd)
	if r.State != "refused" || r.Reason != "This run cannot be stopped from here yet." {
		t.Fatalf("stop over a Codex run: %s/%s, want refused/This run cannot be stopped from here yet.",
			r.State, r.Reason)
	}
}

// The stub announces the listen address before waiting for its own
// temporary home to go away. It must live as long as every daemon under
// test.
func startSeqCodex(t *testing.T) (string, *wsClient, *seqCodex, string) {
	t.Helper()
	home, root := answerHome(t)
	const program = `#!/bin/sh
case "$1" in
  --version) echo 'codex-cli 0.167.0' ;;
  app-server)
    printf '%s\n' "$3" > "$HOME/socket"
    while test -d "$HOME/bin"; do sleep 1; done ;;
  *) exec sleep 600 ;;
esac
`
	if err := os.WriteFile(filepath.Join(root, "bin", "codex"), []byte(program), 0700); err != nil {
		t.Fatal(err)
	}
	runWorkspaceDaemon(t, home, true)
	awaitWorkspace(t, home)
	w := dialWorkspace(t, home)
	id := w.send("session.create", wire.SessionCreateParams{Agent: "codex", Cwd: root, Muted: true})
	var path string
	for end := time.Now().Add(9 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		b, _ := os.ReadFile(filepath.Join(root, "socket"))
		if strings.HasSuffix(string(b), "\n") {
			path = strings.TrimPrefix(strings.TrimSpace(string(b)), "unix://")
			break
		}
	}
	if filepath.Dir(path) != filepath.Join(home, "run", "harness") {
		t.Fatalf("no private app-server socket: %q", path)
	}
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	a := &seqCodex{cwd: root, at: time.Now()}
	server := &http.Server{Handler: a, ReadHeaderTimeout: 5 * time.Second}
	t.Cleanup(func() { server.Close() })
	go server.Serve(ln)
	var reply struct{ Result struct{ ID string } }
	if json.Unmarshal(w.reply(id), &reply) != nil || reply.Result.ID == "" {
		t.Fatal("Codex session did not start")
	}
	return home, w, a, reply.Result.ID
}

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
