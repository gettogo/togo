package main

import (
	"context"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/daemon"
	"github.com/gettogo/togo/helper/internal/daemon/daemontest"
	"github.com/gettogo/togo/helper/internal/rpc"
	"github.com/gettogo/togo/helper/internal/sockd"
	"github.com/gettogo/togo/helper/internal/wire"
	"github.com/gettogo/togo/helper/internal/wire/workspace"
)

// legacyClient is a version 1 client: it starts sessions as a person at
// the desk would, and is never the one that reads the workspace.
func legacyClient(t *testing.T, home string) *wsClient {
	t.Helper()
	c, err := sockd.Dial(context.Background(), daemon.SocketPath(home))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	if err := rpc.WriteFrame(c, []byte(helloRequest)); err != nil {
		t.Fatal(err)
	}
	w := &wsClient{c: c, t: t, id: 1}
	w.reply("1")
	return w
}

// startPi starts the stand-in Pi in a folder of its own, set up by mode
// (see testdata/pi), and waits until it wrote its session file.
func startPi(v1 *wsClient, name, mode string) string {
	v1.t.Helper()
	dir := filepath.Join(os.Getenv("HOME"), name)
	if err := os.MkdirAll(dir, 0700); err != nil {
		v1.t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".pi-test"), []byte(mode), 0600); err != nil {
		v1.t.Fatal(err)
	}
	var sess struct{ ID string }
	v1.must("session.create", wire.SessionCreateParams{Agent: "pi", Cwd: dir, Muted: true}, &sess)
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		if paths, _ := filepath.Glob(filepath.Join(os.Getenv("HOME"), ".pi/agent/sessions/*"+name+"*/*.jsonl")); len(paths) == 1 {
			return sess.ID
		}
		if time.Now().After(deadline) {
			v1.t.Fatalf("Pi in %s never started", name)
		}
	}
}

// seen is what a workspace client reads: conversations by session, and
// the requests open in each.
type seen struct {
	convs map[string]*workspace.Conversation
	open  map[string][]*workspace.Request
}

func look(w *wsClient) seen {
	w.t.Helper()
	s := seen{convs: map[string]*workspace.Conversation{}, open: map[string][]*workspace.Request{}}
	var page workspace.Page
	w.must(wire.MethodWorkspaceRead, workspace.Read{View: "snapshot"}, &page)
	for {
		for _, it := range page.Items {
			switch v := it.(type) {
			case *workspace.Conversation:
				if v.SessionID == "" || v.SupersededBy != "" {
					continue
				}
				// One session shows one conversation: two online is a fault,
				// and one it left is never taken for the one it shows.
				if was := s.convs[v.SessionID]; was != nil && was.Availability == "online" {
					if v.Availability == "online" {
						w.t.Fatalf("session %s has two conversations online: %s and %s", v.SessionID, was.ID, v.ID)
					}
					continue
				}
				s.convs[v.SessionID] = v
			case *workspace.Request:
				if v.State == "open" {
					s.open[v.ConversationID] = append(s.open[v.ConversationID], v)
				}
			}
		}
		if page.Next == "" {
			return s
		}
		w.must(wire.MethodWorkspaceRead, workspace.Read{View: "snapshot", Page: page.Next}, &page)
	}
}

// lookUntil reads until ok holds, for up to limit.
func lookUntil(w *wsClient, limit time.Duration, what string, ok func(seen) bool) seen {
	w.t.Helper()
	var s seen
	for deadline := time.Now().Add(limit); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		if s = look(w); ok(s) {
			return s
		}
	}
	w.t.Fatalf("%s: never seen; conversations %d, open requests %v", what, len(s.convs), s.open)
	return s
}

func online(s seen, session string) bool {
	c := s.convs[session]
	return c != nil && c.Agent == "pi" && c.Availability == "online"
}

// Every terminal session is a conversation in the workspace, read by a
// client that never uses a version 1 method: one that ran before the
// daemon did, one started later before its first prompt, and a question
// on the screen of a session nobody opened. Killed and started again, the
// daemon shows the same conversations and the same single open request.
func TestTerminalSessionsInTheWorkspace(t *testing.T) {
	home := piHome(t)
	runWorkspaceDaemon(t, home, false)
	before := startPi(legacyClient(t, home), "before", "")
	daemontest.Stop(t, home)

	runWorkspaceDaemon(t, home, true)
	awaitWorkspace(t, home)
	w := dialWorkspace(t, home)
	lookUntil(w, 20*time.Second, "a session older than the daemon", func(s seen) bool { return online(s, before) })

	v1 := legacyClient(t, home)
	quiet := startPi(v1, "quiet", "quiet")
	s := lookUntil(w, 20*time.Second, "a new session before its first prompt", func(s seen) bool { return online(s, quiet) })
	var page workspace.Page
	w.must(wire.MethodWorkspaceRead, workspace.Read{View: "messages", ConversationID: s.convs[quiet].ID, Direction: "after"}, &page)
	for _, it := range page.Items {
		if m, ok := it.(*workspace.Message); ok && m.Author == "user" {
			t.Fatal("the quiet session has a prompt")
		}
	}

	asking := startPi(v1, "asking", "ask")
	s = lookUntil(w, 30*time.Second, "a question in a session nobody opened", func(s seen) bool {
		return online(s, asking) && len(s.open[s.convs[asking].ID]) > 0
	})
	ids := map[string]string{}
	for _, id := range []string{before, quiet, asking} {
		ids[id] = s.convs[id].ID
	}
	asked := s.open[ids[asking]]
	if len(asked) != 1 {
		t.Fatalf("the question is open %d times", len(asked))
	}

	if err := syscall.Kill(daemonPID(t, home), syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	waitDaemonGone(t, home)
	runWorkspaceDaemon(t, home, true)
	awaitWorkspace(t, home)
	w = dialWorkspace(t, home)
	same := func(s seen) bool {
		for session, id := range ids {
			if !online(s, session) || s.convs[session].ID != id {
				return false
			}
		}
		return true
	}
	lookUntil(w, 30*time.Second, "the same conversations after the restart", same)
	// The question stays one open request under its id while the daemon
	// takes up the session again, not a second card beside the first.
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(250 * time.Millisecond) {
		s = look(w)
		if !same(s) {
			t.Fatal("a conversation changed after the restart")
		}
		total := 0
		for _, open := range s.open {
			total += len(open)
		}
		got := s.open[ids[asking]]
		if total != 1 || len(got) != 1 || got[0].ID != asked[0].ID {
			t.Fatalf("after the restart %d requests are open (%d in the asking session), want only %s", total, len(got), asked[0].ID)
		}
	}
}
