package main

import (
	"encoding/json"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/fakeapi"
	"github.com/gettogo/togo/helper/internal/harness/sessiongen"
	"github.com/gettogo/togo/helper/internal/standin/answers"
	"github.com/gettogo/togo/helper/internal/wire"
	"github.com/gettogo/togo/helper/internal/wire/workspace"
)

func TestKillAnswerOpenCode(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "opencode")
	if out, err := exec.Command("go", "build", "-o", bin, "./testdata/answeropencode").CombinedOutput(); err != nil {
		t.Fatalf("build stand-in: %v %s", err, out)
	}
	t.Run("before_http_reply", func(t *testing.T) { killOpenCodeAnswer(t, bin, true) })
	t.Run("after_http_reply", func(t *testing.T) { killOpenCodeAnswer(t, bin, false) })
}

func killOpenCodeAnswer(t *testing.T, bin string, hold bool) {
	home, root := answerHome(t)
	t.Setenv("TOGO_STANDIN_SINGLE_SESSION", "1")
	if err := os.Symlink(bin, filepath.Join(root, "bin", "opencode")); err != nil {
		t.Fatal(err)
	}
	if hold {
		if err := os.WriteFile(filepath.Join(root, ".hold-form"), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	runWorkspaceDaemon(t, home, true)
	awaitWorkspace(t, home)
	w := dialWorkspace(t, home)
	var sess struct{ ID string }
	w.must("session.create", wire.SessionCreateParams{Agent: "opencode", Cwd: root, Muted: true}, &sess)
	c, _ := openCodeChat(w, "send", false)
	if r := sendPi(w, "ask", c, "now", "ASK Which color?"); r.State != "accepted" {
		t.Fatal(r.State, r.Reason)
	}
	waitPiReceipt(w, "ask", "applied")
	c, q := awaitAnswer(t, w, sess.ID)
	if q.Choices[0].Label != "Red" {
		t.Fatalf("unexpected first choice: %v", q.Choices[0])
	}
	cmd := answerFor(c, q, "opencode-answer")
	id, path := openCodeForm(t, root)
	observer := dialWorkspace(t, home)
	w.send(wire.MethodWorkspaceCommand, cmd)
	for until := time.Now().Add(10 * time.Second); time.Now().Before(until); time.Sleep(10 * time.Millisecond) {
		if lines, _ := fakeapi.ReadLines(filepath.Join(root, ".form-posts"), 0); len(lines) > 0 {
			break
		}
	}
	checkOpenCodePost(t, root, path)
	if hold {
		if r := readPiReceipt(t, observer, cmd.CommandID); r.State != "accepted" {
			t.Fatalf("before HTTP reply: %s/%s", r.State, r.Reason)
		}
	} else {
		waitPiReceipt(observer, cmd.CommandID, "applied")
	}
	if hold {
		for _, step := range []string{"first", "second"} {
			if err := os.WriteFile(filepath.Join(root, ".fail-form-"+step), nil, 0600); err != nil {
				t.Fatal(err)
			}
		}
	}
	w2, started := killAndRecover(t, home)
	state, reason := "applied", ""
	if hold {
		// The proxy held the POST before the agent saw it. The pending
		// list still includes this form. Recovery cannot know the answer
		// was lost, so neither replay nor a new command may send it again.
		c, run := openCodeChat(w2, "queue", true)
		// Neither a failed form read nor the other, empty permission list
		// proves that this request went away. Wait past the close grace.
		phone := legacyClient(t, home)
		restored := openCodePhoneForm(phone, sess.ID, id)
		if a := restored.Question.Answerable; a == nil || *a {
			t.Fatal("phone offers another answer after the desktop POST")
		}
		var result harness.ActionResult
		phone.must(harness.MethodAction, openCodePhoneAnswer(sess.ID, restored.ID), &result)
		if result.Result != harness.ResultFailed || result.Message != "An earlier answer may have reached this question. Check the terminal" {
			t.Fatalf("phone after interrupted desktop answer: %+v", result)
		}
		r := readPiReceipt(t, w2, cmd.CommandID)
		if r.State != "uncertain" || r.Reason != "delivery_unknown" || r.RequestID != q.ID {
			t.Fatalf("pending after restart: %+v", r)
		}
		if got := commandPi(w2, cmd); got != r {
			t.Fatalf("pending replay: %+v, want %+v", got, r)
		}
		pending := requestNow(w2, q.ID)
		if pending == nil || pending.State != "uncertain" || pending.RunID != q.RunID {
			t.Fatalf("form before restart: %+v, after: %+v", q, pending)
		}
		retry := answerFor(c, pending, "another-answer")
		if got := commandPi(w2, retry); got.State != "refused" || got.Reason != "answer_uncertain" {
			t.Fatalf("another answer while in doubt: %+v", got)
		}
		// A real cancellation closes the form without crediting our answer.
		stop := workspace.Command{Op: "stop", CommandID: "interrupt", ConversationID: c.ID, Generation: c.Generation, RunID: run.ID, RunRev: run.Rev}
		if got := commandPi(w2, stop); got.State != "accepted" {
			t.Fatalf("interrupt: %+v", got)
		}
		waitPiReceipt(w2, stop.CommandID, "applied")
		state, reason = "settled", "closed_unknown"
	} else {
		openCodeChat(w2, "send", false)
	}
	r := readPiReceipt(t, w2, cmd.CommandID)
	until := time.Now().Add(10 * time.Second)
	for hold && r.State == "uncertain" && r.Reason == "delivery_unknown" && time.Now().Before(until) {
		time.Sleep(20 * time.Millisecond)
		r = readPiReceipt(t, w2, cmd.CommandID)
	}
	if r.State != state || r.Reason != reason || r.RequestID != q.ID {
		t.Fatalf("after restart: %+v, want %s/%s for %s", r, state, reason, q.ID)
	}
	if got := commandPi(w2, cmd); got != r {
		t.Fatalf("replay: %+v, want %+v", got, r)
	}
	settleKill(t, started, 3*time.Second)
	checkOpenCodePost(t, root, path)
	got, err := answers.Read(root, sess.ID)
	if err != nil {
		t.Fatal(err)
	}
	if hold && len(got) != 0 || !hold && (len(got) != 1 || got[0].Request != id || got[0].Answer != "Red") {
		t.Fatalf("stand-in answers (hold=%v): %+v", hold, got)
	}
	if got := readPiReceipt(t, w2, cmd.CommandID); got != r {
		t.Fatalf("later: %+v, want %+v", got, r)
	}
}

// Get the original form identity from the agent, independently of the
// workspace request ID and the path chosen by the adapter.
func openCodeForm(t *testing.T, root string) (string, string) {
	t.Helper()
	lines, _ := fakeapi.ReadLines(sessiongen.OpenCodeJournal(root), 0)
	for _, line := range lines {
		var e struct {
			Type string
			Data struct {
				Form struct{ ID, SessionID string }
			}
		}
		if json.Unmarshal(line, &e) == nil && e.Type == "form.created" {
			f := e.Data.Form
			if f.ID != "" && f.SessionID != "" {
				return f.ID, "/api/session/" + f.SessionID + "/form/" + f.ID + "/reply"
			}
		}
	}
	t.Fatal("no form in the OpenCode journal")
	return "", ""
}

func checkOpenCodePost(t *testing.T, root, path string) {
	t.Helper()
	lines, _ := fakeapi.ReadLines(filepath.Join(root, ".form-posts"), 0)
	if len(lines) != 1 {
		t.Fatalf("OpenCode received %d replies, want one", len(lines))
	}
	var post struct {
		Path string
		Body struct{ Answer map[string]string }
	}
	if json.Unmarshal(lines[0], &post) != nil || post.Path != path || !maps.Equal(post.Body.Answer, map[string]string{"q0": "Red"}) {
		t.Fatalf("got %s, want POST %s with q0 Red", lines[0], path)
	}
}
