package main

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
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
	dials      int
	slowLooks  bool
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
	a.mu.Lock()
	a.dials++
	a.mu.Unlock()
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
			if a.slowLooks {
				// The tmux stand-in finds the agent's pane from now on.
				os.WriteFile(filepath.Join(a.cwd, "joined"), nil, 0600)
			}
		}
	}
}

// ask raises the waiting question on the live connection and keeps it
// pending: the daemon's answer arrives as a response frame, which the
// counters above record.
func (a *seqCodex) ask(t *testing.T, w *wsClient, session string) {
	t.Helper()
	for deadline := time.Now().Add(15 * time.Second); ; time.Sleep(100 * time.Millisecond) {
		missing := a.unready(look(w).convs[session])
		if len(missing) == 0 {
			break
		}
		if !time.Now().Before(deadline) {
			a.mu.Lock()
			dials, resumes := a.dials, a.resumes
			a.mu.Unlock()
			t.Fatalf("active Codex turn never seen: missing %s; the daemon connected %d times and joined the thread %d times",
				strings.Join(missing, ", "), dials, resumes)
		}
	}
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

// unready lists what the conversation still lacks before the stand-in
// may ask on its live turn: the four conditions, each by name.
func (a *seqCodex) unready(c *workspace.Conversation) []string {
	if c == nil {
		return []string{"the conversation"}
	}
	var out []string
	if c.Availability != "online" {
		out = append(out, "availability (it is "+strconv.Quote(c.Availability)+")")
	}
	if c.ActiveRunID == "" {
		out = append(out, "active run")
	}
	if c.LatestMessageID == "" {
		out = append(out, "latest message")
	}
	a.mu.Lock()
	joined := a.joined != nil
	a.mu.Unlock()
	if !joined {
		out = append(out, "joined")
	}
	return out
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
	return startSeqCodexLooking(t, false)
}

// startSeqCodexLooking is startSeqCodex; with slowLooks every look for the
// agent's pane, slow as on a busy machine, fails until the daemon has
// joined the stand-in.
func startSeqCodexLooking(t *testing.T, slowLooks bool) (string, *wsClient, *seqCodex, string) {
	t.Helper()
	home, root := answerHome(t)
	if slowLooks {
		slowPaneLooks(t, root)
	}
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
	a := &seqCodex{cwd: root, at: time.Now(), slowLooks: slowLooks}
	server := &http.Server{Handler: a, ReadHeaderTimeout: 5 * time.Second}
	t.Cleanup(func() { server.Close() })
	go server.Serve(ln)
	var reply struct{ Result struct{ ID string } }
	if json.Unmarshal(w.reply(id), &reply) != nil || reply.Result.ID == "" {
		t.Fatal("Codex session did not start")
	}
	return home, w, a, reply.Result.ID
}
