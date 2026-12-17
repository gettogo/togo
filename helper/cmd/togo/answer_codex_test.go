package main

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/gettogo/togo/helper/internal/harness/sessiongen"
	"github.com/gettogo/togo/helper/internal/wire"
)

// The test owns the socket so it can count replies across a daemon death.
// A server request belongs to one connection. Keep it pending without a
// resolution and resume only the live turn on the next connection. A
// reply on the old connection is not proof Codex took it.
type answerCodex struct {
	cwd     string
	at      time.Time
	mu      sync.Mutex
	replies []codexReply
	resumes int
	joined  *websocket.Conn
}

type codexReply struct {
	ID     json.RawMessage
	Method string
	Params struct{ ThreadID string }
	Result json.RawMessage
	Error  json.RawMessage
}

func (a *answerCodex) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	ws, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer ws.CloseNow()
	ctx := r.Context()
	const thread = answerThread
	for {
		var msg codexReply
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
		case "model/list", "thread/list":
			result = map[string]any{"data": []any{}}
		}
		if wsjson.Write(ctx, ws, map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": result}) != nil {
			return
		}
		if msg.Method == "thread/resume" {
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

const answerThread = "019b0123-0000-7000-8000-001122334455"

func (a *answerCodex) ask(t *testing.T, w *wsClient, session string) {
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
	event := sessiongen.CodexAsk(73, answerThread, "turn-1", "ask-1", "direction", "Direction", "Which way?", "East", "West")
	event["jsonrpc"] = "2.0"
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := wsjson.Write(ctx, ws, event); err != nil {
		t.Fatal(err)
	}
}

func (a *answerCodex) counts() (int, int) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.replies), a.resumes
}

func (a *answerCodex) check(t *testing.T) {
	t.Helper()
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.replies) != 1 {
		t.Fatalf("Codex received %d replies, want one", len(a.replies))
	}
	m := a.replies[0]
	var result struct {
		Answers map[string]struct{ Answers []string }
	}
	if err := json.Unmarshal(m.Result, &result); err != nil {
		t.Fatalf("bad Codex reply: %v", err)
	}
	choices := result.Answers["direction"].Answers
	if string(m.ID) != "73" || len(m.Error) > 0 || len(result.Answers) != 1 || len(choices) != 1 || choices[0] != "East" {
		t.Fatalf("wrong reply to the server request: id %s answers %v", m.ID, result.Answers)
	}
}

// The stub announces the listen address before waiting for its own
// temporary home to go away. It must live as long as both daemons.
func startAnswerCodex(t *testing.T) (string, *wsClient, *answerCodex, string) {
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
	a := &answerCodex{cwd: root, at: time.Now()}
	server := &http.Server{Handler: a, ReadHeaderTimeout: 5 * time.Second}
	t.Cleanup(func() { server.Close() })
	go server.Serve(ln)
	var reply struct{ Result struct{ ID string } }
	if json.Unmarshal(w.reply(id), &reply) != nil || reply.Result.ID == "" {
		t.Fatal("Codex session did not start")
	}
	return home, w, a, reply.Result.ID
}

func TestKillAnswerCodexAfterReply(t *testing.T) {
	home, w, a, session := startAnswerCodex(t)
	a.ask(t, w, session)
	c, q := awaitAnswer(t, w, session)
	cmd := answerFor(c, q, "codex-answer")
	id := w.send(wire.MethodWorkspaceCommand, cmd)
	for until := time.Now().Add(10 * time.Second); time.Now().Before(until); time.Sleep(10 * time.Millisecond) {
		if n, _ := a.counts(); n > 0 {
			break
		}
	}
	if n, m := a.counts(); n == 0 {
		t.Fatalf("missing reply after %d resumes: %s", m, w.reply(id))
	}
	a.check(t)
	_, before := a.counts()
	w2, _ := killAndRecover(t, home)
	for until := time.Now().Add(15 * time.Second); time.Now().Before(until); time.Sleep(50 * time.Millisecond) {
		if _, now := a.counts(); now > before {
			break
		}
	}
	if _, now := a.counts(); now <= before {
		t.Fatal("restarted daemon did not resume the thread")
	}
	waitForAnswerSession(w2, c)
	receipt := readPiReceipt(t, w2, cmd.CommandID)
	for until := time.Now().Add(10 * time.Second); receipt.State == "uncertain" && receipt.Reason == "delivery_unknown" && time.Now().Before(until); {
		time.Sleep(50 * time.Millisecond)
		receipt = readPiReceipt(t, w2, cmd.CommandID)
	}
	if receipt.RequestID != q.ID || receipt.State != "settled" || receipt.Reason != "closed_unknown" {
		t.Fatalf("after restart: %+v", receipt)
	}
	if got := commandPi(w2, cmd); got != receipt {
		t.Fatalf("replay: %s/%s", got.State, got.Reason)
	}
	time.Sleep(3 * time.Second)
	a.check(t)
	if got := readPiReceipt(t, w2, cmd.CommandID); got != receipt {
		t.Fatalf("receipt changed: %+v", got)
	}
}
