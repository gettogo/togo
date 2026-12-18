package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/awake"
	"github.com/gettogo/togo/helper/internal/daemon"
	"github.com/gettogo/togo/helper/internal/daemon/daemontest"
	"github.com/gettogo/togo/helper/internal/rpc"
	"github.com/gettogo/togo/helper/internal/standin/answers"
	"github.com/gettogo/togo/helper/internal/tmux/tmuxtest"
	"github.com/gettogo/togo/helper/internal/wire"
	"github.com/gettogo/togo/helper/internal/wire/workspace"
	wsrpc "github.com/gettogo/togo/helper/internal/workspace/rpc"
)

// piHost is one helper host on this Mac: its own TOGO_HOME and socket,
// its own private tmux server and its own stand-in Pi under its own HOME.
// The environment it runs with is handed to its daemon alone; the test
// process keeps its own.
type piHost struct {
	name  string
	home  string // TOGO_HOME; the socket and lock live under it
	root  string // the stand-in's HOME
	cwd   string // root/proj: the project name both hosts share
	label string // the host's private tmux server
	env   []string
}

// twoPiHosts builds and starts two independent helpers. Their tmux servers
// sit in one private socket folder under different labels. mode is the
// stand-in's .pi-test for each host, empty for none.
func twoPiHosts(t *testing.T, modeA, modeB string) (*piHost, *piHost) {
	t.Helper()
	tmp := fixtureDir(t)
	// The test process reaches both private servers, and their cleanup
	// stops them, through this folder.
	t.Setenv("TMUX_TMPDIR", tmp)
	a := newPiHost(t, "a", tmp, modeA)
	b := newPiHost(t, "b", tmp, modeB)
	// Runs before the homes are removed: a red run names why each send
	// its daemon gave up on did not go.
	t.Cleanup(func() {
		if t.Failed() {
			notSent(t, a)
			notSent(t, b)
		}
	})
	startPiHost(t, a)
	startPiHost(t, b)
	return a, b
}

// notSent logs the host's daemon lines on sends it did not send.
func notSent(t *testing.T, h *piHost) {
	data, _ := os.ReadFile(filepath.Join(h.home, "log", "daemon.log"))
	for line := range strings.Lines(string(data)) {
		if strings.Contains(line, "was not sent") {
			t.Logf("host %s: %s", h.name, strings.TrimSpace(line))
		}
	}
}

// newPiHost builds the host's stand-in Pi and allocates its home, tmux
// label and environment. It does not start the daemon.
func newPiHost(t *testing.T, name, tmuxTmp, mode string) *piHost {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(root, "bin")
	if out, err := exec.Command("go", "build", "-o", filepath.Join(bin, "pi"), "./testdata/pi").CombinedOutput(); err != nil {
		t.Fatalf("build pi for host %s: %v %s", name, err, out)
	}
	cwd := filepath.Join(root, "proj")
	if err := os.MkdirAll(cwd, 0o700); err != nil {
		t.Fatal(err)
	}
	if mode != "" {
		if err := os.WriteFile(filepath.Join(cwd, ".pi-test"), []byte(mode), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, ".profile"), []byte("export PATH=\"$HOME/bin:$PATH\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	home := fixtureDir(t)
	label := tmuxtest.New(t).Socket[1]
	t.Cleanup(func() { daemontest.Stop(t, home) })
	// Every TOGO_ variable of the caller is dropped below, so the test
	// switches TestMain sets for every daemon are carried here by name: the
	// daemon never holds this machine awake or reads its power state. The
	// agents' config roots are cleared so hooks only ever land under the
	// host's own HOME. No other switch is carried: the relay ones would
	// only loosen what the daemon may reach.
	own := map[string]string{
		"TOGO_HOME":                   home,
		wsrpc.EnvSwitch:               "1",
		awakeTestEnv:                  "1",
		"TOGO_TMUX_LABEL":             label,
		"CLAUDE_CONFIG_DIR":           "",
		"CODEX_HOME":                  "",
		"GEMINI_CLI_HOME":             "",
		"COPILOT_HOME":                "",
		"VIBE_HOME":                   "",
		"TMUX":                        "",
		"TMUX_TMPDIR":                 tmuxTmp,
		"HOME":                        root,
		"SHELL":                       "/bin/sh",
		"PATH":                        bin + ":" + os.Getenv("PATH"),
		"PI_CODING_AGENT_DIR":         "",
		"PI_CODING_AGENT_SESSION_DIR": "",
	}
	var env []string
	for _, kv := range os.Environ() {
		// Nothing of the caller's own Togo or tmux reaches the host.
		k, _, _ := strings.Cut(kv, "=")
		if _, set := own[k]; !set && !strings.HasPrefix(k, "TOGO_") {
			env = append(env, kv)
		}
	}
	for k, v := range own {
		env = append(env, k+"="+v)
	}
	return &piHost{name: name, home: home, root: root, cwd: cwd, label: label, env: env}
}

// startPiHost starts the host's daemon with the host's environment, as
// daemon.Start does with the caller's, waits until it offers the workspace
// and checks it runs with the test switches: it reports keeping awake as
// unsupported on this Mac, which does support it.
func startPiHost(t *testing.T, h *piHost) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(h.home, "log"), 0o700); err != nil {
		t.Fatal(err)
	}
	log, err := os.OpenFile(filepath.Join(h.home, "log", "daemon.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()
	cmd := exec.Command(togoBin, "daemon")
	cmd.Env, cmd.Stdout, cmd.Stderr = h.env, log, log
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go cmd.Wait()
	c, err := daemon.Connect(context.Background(), daemon.SocketPath(h.home), func() error { return nil }, 20*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	c.Close()
	awaitWorkspace(t, h.home)
	var st awake.Status
	dialWorkspace(t, h.home).must(awake.MethodStatus, struct{}{}, &st)
	if st.PlatformSupported {
		t.Fatalf("host %s's daemon may hold this machine awake: %+v", h.name, st)
	}
}

// hostTmux runs tmux on the host's private server.
func hostTmux(t *testing.T, h *piHost, args ...string) string {
	t.Helper()
	out, err := exec.Command("tmux", append([]string{"-L", h.label}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("tmux on host %s: %v %s", h.name, err, out)
	}
	return strings.TrimSpace(string(out))
}

// hostChat starts the host's stand-in Pi and returns a client on the
// host, the chat and its session. It then checks the daemon ran with the
// host's environment: its one pane is on the host's own tmux server, in
// the host's folder, and the transcript lies under the host's HOME.
func hostChat(t *testing.T, h *piHost) (*wsClient, *workspace.Conversation, string) {
	t.Helper()
	w := dialWorkspace(t, h.home)
	var sess struct{ ID string }
	w.must("session.create", wire.SessionCreateParams{Agent: "pi", Cwd: h.cwd, Muted: true}, &sess)
	conv, _ := piChat(w, false)
	if got := hostTmux(t, h, "list-panes", "-a", "-F", "#{pane_current_path}"); got != h.cwd {
		t.Fatalf("host %s's tmux server holds panes in %q, want only %s", h.name, got, h.cwd)
	}
	if paths, _ := filepath.Glob(filepath.Join(h.root, ".pi/agent/sessions/*/*.jsonl")); len(paths) != 1 {
		t.Fatalf("host %s's Pi keeps %d transcripts under its HOME, want 1", h.name, len(paths))
	}
	return w, conv, sess.ID
}

// keyLog is the host's stand-in log of every key it read.
func keyLog(t *testing.T, h *piHost) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(h.cwd, ".pi-events"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	return string(data)
}

// keys counts the host's keys of one kind for a text.
func keys(t *testing.T, h *piHost, kind, text string) int {
	t.Helper()
	return countPiKeystrokeIn(t, h.cwd, kind, piHash(text))
}

// holdTurn sends "hold" and returns the run it opens; the stand-in keeps
// the turn open until Stop or .pi-turn.
func holdTurn(t *testing.T, w *wsClient, conv *workspace.Conversation, id string) *workspace.Run {
	t.Helper()
	if r := sendPi(w, id, conv, "now", "hold"); r.State != "accepted" {
		t.Fatalf("hold %s: %+v", id, r)
	}
	waitPiReceipt(w, id, "applied")
	_, run := piChat(w, true)
	return run
}

// endedRun is the id of the conversation's last ended run in the host's
// snapshot, or "" while it has none or a turn is running.
func endedRun(w *wsClient, conv string) string {
	w.t.Helper()
	var page workspace.Page
	w.must(wire.MethodWorkspaceRead, workspace.Read{View: "snapshot"}, &page)
	id := ""
	for _, it := range page.Items {
		switch v := it.(type) {
		case *workspace.Conversation:
			if v.ID == conv && v.ActiveRunID != "" {
				return ""
			}
		case *workspace.Run:
			if v.ConversationID == conv && v.EndedAt != nil {
				id = v.ID
			}
		}
	}
	return id
}

// waitTurnClosed waits until the host shows a turn of the conversation
// ended that had not ended before, and none running.
func waitTurnClosed(t *testing.T, w *wsClient, conv, before string) {
	t.Helper()
	for deadline := time.Now().Add(15 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		if id := endedRun(w, conv); id != "" && id != before {
			return
		}
	}
	t.Fatalf("no turn of %s ended after %q", conv, before)
}

// killHost kills the host's daemon and, with tmux, its tmux server too,
// so the agent process dies as well.
func killHost(t *testing.T, h *piHost, tmux bool) {
	t.Helper()
	if err := syscall.Kill(daemonPID(t, h.home), syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	waitDaemonGone(t, h.home)
	if tmux {
		hostTmux(t, h, "kill-server")
	}
}

// lookReceipt reads a receipt, or the error of a host that has none.
func lookReceipt(t *testing.T, w *wsClient, id string) (workspace.Receipt, *rpc.Error) {
	t.Helper()
	raw := w.reply(w.send(wire.MethodWorkspaceRead, workspace.Read{View: "receipt", CommandID: id}))
	var r struct {
		Result workspace.Receipt
		Error  *rpc.Error
	}
	if err := json.Unmarshal(raw, &r); err != nil {
		t.Fatalf("receipt %s: %v %s", id, err, raw)
	}
	return r.Result, r.Error
}

// noReceipt wants the host to hold no receipt for any of ids: each read
// fails as not found, not with some other error.
func noReceipt(t *testing.T, w *wsClient, host string, ids ...string) {
	t.Helper()
	for _, id := range ids {
		if r, e := lookReceipt(t, w, id); e == nil || e.Code != rpc.CodeNotFound {
			t.Errorf("%s answers %s with %+v and %+v, want not found", host, id, r, e)
		}
	}
}

// receipts reads the stored receipts of commands.
func receipts(t *testing.T, w *wsClient, ids ...string) map[string]workspace.Receipt {
	t.Helper()
	out := map[string]workspace.Receipt{}
	for _, id := range ids {
		r, e := lookReceipt(t, w, id)
		if e != nil {
			t.Fatalf("receipt %s: %+v", id, e)
		}
		out[id] = r
	}
	return out
}

// framesThrough reads the follower's events, each continuing the last,
// through the receipt of command, and returns them all.
func framesThrough(t *testing.T, w *wsClient, cursor, command string) [][]byte {
	t.Helper()
	var out [][]byte
	end := time.Now().Add(eventsWait)
	for {
		var raw []byte
		if len(w.events) > 0 {
			raw, w.events = w.events[0], w.events[1:]
		} else {
			var err error
			if raw, err = w.frameBy(end); err != nil {
				t.Fatalf("waiting for %s after %s: %v", command, cursor, err)
			}
		}
		var n struct{ Params workspace.Event }
		json.Unmarshal(raw, &n)
		if n.Params.Previous != cursor {
			t.Fatalf("event %s does not continue %s", raw, cursor)
		}
		cursor = n.Params.Cursor
		out = append(out, raw)
		if bytes.Contains(raw, []byte(`"kind":"receipt","id":"`+command+`"`)) {
			return out
		}
	}
}

// mentions reports the first of the ids any frame carries.
func mentions(frames [][]byte, ids ...string) string {
	for _, f := range frames {
		for _, id := range ids {
			if id != "" && bytes.Contains(f, []byte(id)) {
				return id
			}
		}
	}
	return ""
}

// draft puts a draft and wants it applied.
func draft(t *testing.T, w *wsClient, id string, conv *workspace.Conversation, rev, text string) workspace.Receipt {
	t.Helper()
	r := commandPi(w, workspace.Command{CommandID: id, Op: "draft.put", ConversationID: conv.ID,
		Generation: conv.Generation, DraftRev: rev, Text: &text})
	if r.State != "applied" {
		t.Fatalf("draft %s: %+v", id, r)
	}
	return r
}

// openRequest starts a stand-in OpenCode on the host beside its Pi and has
// it ask a question: a real open request while its turn runs, raised by
// command ask1. Pi raises none the workspace can answer.
func openRequest(t *testing.T, w *wsClient, h *piHost) (*workspace.Conversation, *workspace.Run, *workspace.Request) {
	t.Helper()
	if out, err := exec.Command("go", "build", "-o", filepath.Join(h.root, "bin", "opencode"), "../togo-standin").CombinedOutput(); err != nil {
		t.Fatalf("build the stand-in OpenCode: %v %s", err, out)
	}
	cwd := filepath.Join(h.root, "oc")
	if err := os.MkdirAll(cwd, 0o700); err != nil {
		t.Fatal(err)
	}
	w.must("session.create", wire.SessionCreateParams{Agent: "opencode", Cwd: cwd, Muted: true}, &struct{}{})
	conv, _ := openCodeChat(w, "send", false)
	if r := sendPi(w, "ask1", conv, "now", "ASK Which color?"); r.State != "accepted" {
		t.Fatalf("ask: %+v", r)
	}
	waitPiReceipt(w, "ask1", "applied")
	openCodeChat(w, "answer", true)
	// The offer and its request are taken from one snapshot. A question
	// can arrive ahead of its turn and stays on a run of its own beside
	// the active one, so the request is found by conversation and
	// generation, not by the active run.
	items := snapshotItems(w)
	for _, it := range items {
		conv, ok := it.(*workspace.Conversation)
		if !ok || conv.Agent != "opencode" || !slices.Contains(conv.Actions, "answer") || conv.ActiveRunID == "" {
			continue
		}
		var run *workspace.Run
		var req *workspace.Request
		for _, it := range items {
			switch v := it.(type) {
			case *workspace.Run:
				if v.ID == conv.ActiveRunID {
					run = v
				}
			case *workspace.Request:
				if v.ConversationID == conv.ID && v.Generation == conv.Generation && v.State == "open" && len(v.Choices) > 0 {
					req = v
				}
			}
		}
		if run != nil && req != nil {
			return conv, run, req
		}
	}
	t.Fatalf("OpenCode offers an answer but no request is open: %d items", len(items))
	return nil, nil, nil
}

// snapshotItems is every page of one snapshot.
func snapshotItems(w *wsClient) workspace.Items {
	w.t.Helper()
	var page workspace.Page
	w.must(wire.MethodWorkspaceRead, workspace.Read{View: "snapshot"}, &page)
	items := page.Items
	for page.Next != "" {
		w.must(wire.MethodWorkspaceRead, workspace.Read{View: "snapshot", Page: page.Next}, &page)
		items = append(items, page.Items...)
	}
	return items
}

// requestNow is the request id as the host's snapshot shows it, nil when
// it shows none.
func requestNow(w *wsClient, id string) *workspace.Request {
	for _, it := range snapshotItems(w) {
		if r, ok := it.(*workspace.Request); ok && r.ID == id {
			return r
		}
	}
	return nil
}

// answersTaken is every answer the host's stand-in OpenCode took, in all
// its sessions.
func answersTaken(t *testing.T, h *piHost) []answers.Answer {
	t.Helper()
	paths, _ := filepath.Glob(answers.Path(h.root, "*"))
	var all []answers.Answer
	for _, p := range paths {
		session := strings.TrimSuffix(strings.TrimPrefix(filepath.Base(p), "answers-"), ".jsonl")
		got, err := answers.Read(h.root, session)
		if err != nil {
			t.Fatal(err)
		}
		all = append(all, got...)
	}
	return all
}

// awaitAnswers waits until the host's stand-in took n answers.
func awaitAnswers(t *testing.T, h *piHost, n int) []answers.Answer {
	t.Helper()
	var got []answers.Answer
	for deadline := time.Now().Add(15 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		if got = answersTaken(t, h); len(got) >= n {
			break
		}
	}
	if len(got) != n {
		t.Fatalf("host %s's OpenCode took %d answers, want %d: %+v", h.name, len(got), n, got)
	}
	return got
}

// answerFiles is everything the host's stand-in OpenCode has been
// answered: its answer records and its server's journal.
func answerFiles(t *testing.T, h *piHost) string {
	t.Helper()
	var all strings.Builder
	for _, dir := range []string{".togo-standin", ".togo-test"} {
		filepath.WalkDir(filepath.Join(h.root, dir), func(p string, d os.DirEntry, err error) error {
			if err == nil && !d.IsDir() {
				data, _ := os.ReadFile(p)
				all.WriteString(p + "\n" + string(data) + "\n")
			}
			return nil
		})
	}
	return all.String()
}
