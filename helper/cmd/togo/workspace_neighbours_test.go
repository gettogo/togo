package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/rpc"
	"github.com/gettogo/togo/helper/internal/wire"
	"github.com/gettogo/togo/helper/internal/wire/workspace"
)

// neighbour is one session in a folder another session of the same agent
// shares, and the words only its prompts carry.
type neighbour struct{ id, words string }

// standInHome is piHome with the omp stand-in on the PATH as well.
func standInHome(t *testing.T) string {
	t.Helper()
	built := filepath.Join(t.TempDir(), "togo-standin")
	if out, err := exec.Command("go", "build", "-o", built, "../togo-standin").CombinedOutput(); err != nil {
		t.Fatalf("build stand-in: %v %s", err, out)
	}
	home := piHome(t)
	if err := os.Symlink(built, filepath.Join(os.Getenv("HOME"), "bin", "omp")); err != nil {
		t.Fatal(err)
	}
	return home
}

// startIn starts agent in dir and waits until its terminal is drawn.
func startIn(v1 *wsClient, agent, dir string) string {
	v1.t.Helper()
	var sess struct{ ID string }
	v1.must("session.create", wire.SessionCreateParams{Agent: agent, Cwd: dir, Muted: true}, &sess)
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		out, _ := exec.Command("tmux", "-L", os.Getenv("TOGO_TMUX_LABEL"), "capture-pane", "-p", "-t", "="+sess.ID+":").Output()
		if strings.Contains(string(out), "stand-in") || strings.Contains(string(out), "────") {
			return sess.ID
		}
	}
	v1.t.Fatalf("%s never drew its terminal", agent)
	return ""
}

// typeInto types a prompt at the session's terminal, as a person would.
func typeInto(t *testing.T, session, text string) {
	t.Helper()
	tm := func(args ...string) {
		if out, err := exec.Command("tmux", append([]string{"-L", os.Getenv("TOGO_TMUX_LABEL")}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("tmux %v: %v %s", args, err, out)
		}
	}
	tm("send-keys", "-t", "="+session+":", "-l", text)
	tm("send-keys", "-t", "="+session+":", "Enter")
}

// recorded is one conversation of a session and every text it holds.
type recorded struct {
	conv  *workspace.Conversation
	texts []string
}

// readRecord reads every conversation of the sessions, superseded or not,
// with the text of each of their messages.
func readRecord(w *wsClient, ns []neighbour) map[string][]recorded {
	w.t.Helper()
	ours := map[string]bool{}
	for _, n := range ns {
		ours[n.id] = true
	}
	out := map[string][]recorded{}
	var page workspace.Page
	w.must(wire.MethodWorkspaceRead, workspace.Read{View: "snapshot"}, &page)
	for {
		for _, it := range page.Items {
			if c, ok := it.(*workspace.Conversation); ok && ours[c.SessionID] {
				out[c.SessionID] = append(out[c.SessionID], recorded{conv: c, texts: textsOf(w, c.ID)})
			}
		}
		if page.Next == "" {
			return out
		}
		w.must(wire.MethodWorkspaceRead, workspace.Read{View: "snapshot", Page: page.Next}, &page)
	}
}

func textsOf(w *wsClient, conv string) []string {
	var texts []string
	var page workspace.Page
	w.must(wire.MethodWorkspaceRead, workspace.Read{View: "messages", ConversationID: conv, Direction: "after"}, &page)
	for {
		for _, it := range page.Items {
			m, ok := it.(*workspace.Message)
			if !ok {
				continue
			}
			if m.Body != nil {
				texts = append(texts, *m.Body)
			}
			if m.Item != nil && m.Item.User != nil {
				texts = append(texts, m.Item.User.Text)
			}
			if m.Item != nil && m.Item.Assistant != nil {
				texts = append(texts, m.Item.Assistant.Text)
			}
		}
		if page.Next == "" {
			return texts
		}
		w.must(wire.MethodWorkspaceRead, workspace.Read{View: "messages", ConversationID: conv, Direction: "after", Page: page.Next}, &page)
	}
}

// fault says what is wrong with the record of the sessions: a session
// with more than one conversation, or a word of another session in one.
// With done, each session must also show its own words, online.
func fault(rec map[string][]recorded, ns []neighbour, done bool) string {
	for _, n := range ns {
		convs := rec[n.id]
		if len(convs) > 1 {
			var d []string
			for _, c := range convs {
				d = append(d, fmt.Sprintf("%s %s history %s (%s) %d texts", c.conv.ID, c.conv.Availability, c.conv.History, c.conv.HistoryReason, len(c.texts)))
			}
			return fmt.Sprintf("session %s has %d conversations: %s", n.id, len(convs), strings.Join(d, "; "))
		}
		own := false
		for _, c := range convs {
			for _, text := range c.texts {
				own = own || strings.Contains(text, n.words)
				for _, m := range ns {
					if m.id != n.id && strings.Contains(text, m.words) {
						return fmt.Sprintf("session %s shows %q, words of session %s", n.id, text, m.id)
					}
				}
			}
		}
		if done && (len(convs) != 1 || !own || convs[0].conv.Availability != "online") {
			return fmt.Sprintf("session %s: %d conversations, own words %v", n.id, len(convs), own)
		}
	}
	return ""
}

// chatTexts is what version 1's chat of the session shows.
func chatTexts(v1 *wsClient, session string) []string {
	v1.t.Helper()
	// A chat not open yet (the session is new) shows nothing.
	var r struct {
		Result struct{ Items []harness.Item }
		Error  *rpc.Error
	}
	if json.Unmarshal(v1.reply(v1.send("harness.open", map[string]any{"id": session, "limit": 500})), &r) != nil || r.Error != nil {
		return nil
	}
	res := r.Result
	var texts []string
	for _, it := range res.Items {
		if it.User != nil {
			texts = append(texts, it.User.Text)
		}
		if it.Assistant != nil {
			texts = append(texts, it.Assistant.Text)
		}
	}
	return texts
}

// chatFault is fault for version 1's chats.
func chatFault(v1 *wsClient, ns []neighbour, done bool) string {
	for _, n := range ns {
		own := false
		for _, text := range chatTexts(v1, n.id) {
			own = own || strings.Contains(text, n.words)
			for _, m := range ns {
				if m.id != n.id && strings.Contains(text, m.words) {
					return fmt.Sprintf("the chat of %s shows %q, words of session %s", n.id, text, m.id)
				}
			}
		}
		if done && !own {
			return fmt.Sprintf("the chat of %s lacks its own words", n.id)
		}
	}
	return ""
}

// watchRecord reads the record and every chat over and over until every
// session shows its own words, failing at the first look that is wrong;
// then it keeps looking for settle more.
func watchRecord(t *testing.T, w, v1 *wsClient, ns []neighbour, settle time.Duration, home string) {
	t.Helper()
	var last string
	done := time.Time{}
	for deadline := time.Now().Add(45 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		rec := readRecord(w, ns)
		if f := fault(rec, ns, false) + chatFault(v1, ns, false); f != "" {
			t.Fatalf("%s\n%s", f, explainNeighbours(home, ns))
		}
		last = fault(rec, ns, true) + chatFault(v1, ns, true)
		if last == "" && done.IsZero() {
			done = time.Now()
		}
		if !done.IsZero() && time.Since(done) >= settle {
			if last != "" {
				t.Fatalf("%s\n%s", last, explainNeighbours(home, ns))
			}
			return
		}
	}
	t.Fatalf("never settled: %s\n%s", last, explainNeighbours(home, ns))
}

// neighbourFolder makes the folder the sessions share.
func neighbourFolder(t *testing.T, agent string) string {
	t.Helper()
	dir := filepath.Join(os.Getenv("HOME"), "proj")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if agent == "pi" {
		// The stand-in Pi as the real one is: no file before the first
		// prompt, a file of its own, closed between entries.
		if err := os.WriteFile(filepath.Join(dir, ".pi-test"), []byte("real"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func words(i int) string { return fmt.Sprintf("neighbour%dwords", i) }

// testNeighbours starts n sessions of agent in one folder: all at once
// with prompts typed moments apart, or each only after the one before
// has its prompt in the record. The record keeps one conversation per
// session with only its own words, at every look; also after the helper
// restarts and every session is prompted again.
func testNeighbours(t *testing.T, agent string, n int, together bool, late string) {
	home := standInHome(t)
	runWorkspaceDaemon(t, home, true)
	awaitWorkspace(t, home)
	w := dialWorkspace(t, home)
	v1 := legacyClient(t, home)
	dir := neighbourFolder(t, agent)
	if late != "" {
		// omp writes its terminal record only this long after the file.
		if err := os.WriteFile(filepath.Join(dir, ".omp-late-record"), []byte(late), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	var ns []neighbour
	if together {
		for i := range n {
			ns = append(ns, neighbour{id: startIn(v1, agent, dir), words: words(i)})
		}
		// Gaps shorter and longer than the engine's look at the session's
		// state, so a session looks at the folder while only its
		// neighbour's file is there.
		for i, s := range ns {
			typeInto(t, s.id, "ECHO "+s.words)
			time.Sleep([]time.Duration{2500 * time.Millisecond, 400 * time.Millisecond}[i%2])
		}
		watchRecord(t, w, v1, ns, 3*time.Second, home)
	} else {
		for i := range n {
			s := neighbour{id: startIn(v1, agent, dir), words: words(i)}
			if i > 0 {
				// The one before writes again while the new session has
				// nothing of its own yet.
				typeInto(t, ns[i-1].id, "ECHO "+ns[i-1].words+" more")
				time.Sleep(2500 * time.Millisecond)
			}
			ns = append(ns, s)
			typeInto(t, s.id, "ECHO "+s.words)
			watchRecord(t, w, v1, ns, time.Second, home)
		}
	}
	if err := exec.Command("kill", "-9", fmt.Sprint(daemonPID(t, home))).Run(); err != nil {
		t.Fatal(err)
	}
	waitDaemonGone(t, home)
	runWorkspaceDaemon(t, home, true)
	awaitWorkspace(t, home)
	w = dialWorkspace(t, home)
	v1 = legacyClient(t, home)
	watchRecord(t, w, v1, ns, 3*time.Second, home)
	for i := range ns {
		ns[i].words += "again"
	}
	for i := len(ns) - 1; i >= 0; i-- {
		typeInto(t, ns[i].id, "ECHO "+ns[i].words)
	}
	watchRecord(t, w, v1, ns, 3*time.Second, home)
}

func TestNeighbourOMPsTogether(t *testing.T) { testNeighbours(t, "omp", 2, true, "") }
func TestNeighbourOMPsInTurn(t *testing.T)   { testNeighbours(t, "omp", 2, false, "") }
func TestThreeNeighbourOMPs(t *testing.T)    { testNeighbours(t, "omp", 3, true, "") }
func TestNeighbourPisTogether(t *testing.T)  { testNeighbours(t, "pi", 2, true, "") }
func TestNeighbourPisInTurn(t *testing.T)    { testNeighbours(t, "pi", 2, false, "") }
func TestThreeNeighbourPis(t *testing.T)     { testNeighbours(t, "pi", 3, true, "") }

// No word from omp on which file is whose for twelve seconds, twice the
// longest any guess was ever held back: nothing of a neighbour is shown,
// and each session shows its own once the word comes.
func TestNeighbourOMPsWithoutWord(t *testing.T) { testNeighbours(t, "omp", 2, true, "12s") }

// explainNeighbours says, for each session, the file its pane's command
// names, whether that file holds the session's words, and what the
// helper's follow record says, so a failure tells the stand-in from the
// helper.
func explainNeighbours(home string, ns []neighbour) string {
	var b strings.Builder
	for _, n := range ns {
		out, err := exec.Command("tmux", "-L", os.Getenv("TOGO_TMUX_LABEL"), "list-panes", "-t", "="+n.id+":", "-F", "#{pane_start_command}").Output()
		launch := "none"
		if err != nil {
			launch = "unread: " + err.Error()
		}
		words := strings.Fields(strings.NewReplacer(`"`, " ", `\`, " ").Replace(string(out)))
		for i, w := range words {
			if w == "--session" && i+1 < len(words) {
				launch = words[i+1]
			}
		}
		holds := "no file"
		if data, err := os.ReadFile(launch); err == nil {
			holds = fmt.Sprintf("%d bytes, own words %v", len(data), strings.Contains(string(data), n.words))
		}
		record := "no follow record"
		if data, err := os.ReadFile(filepath.Join(home, "run", "follow-"+n.id+".json")); err == nil {
			record = "follow record " + string(data)
		}
		fmt.Fprintf(&b, "%s: launch %s (%s), %s\n", n.id, launch, holds, record)
	}
	return b.String()
}
