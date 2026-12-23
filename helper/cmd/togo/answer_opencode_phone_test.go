package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/fakeapi"
	"github.com/gettogo/togo/helper/internal/wire"
)

// A phone answers the native item directly, without a workspace command
// or receipt. Kill the helper after the POST reached the stand-in but
// before it can learn whether OpenCode took the answer.
func TestKillPhoneAnswerOpenCode(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "opencode")
	if out, err := exec.Command("go", "build", "-o", bin, "./testdata/answeropencode").CombinedOutput(); err != nil {
		t.Fatalf("build stand-in: %v %s", err, out)
	}
	home, root := answerHome(t)
	t.Setenv("TOGO_STANDIN_SINGLE_SESSION", "1")
	if err := os.Symlink(bin, filepath.Join(root, "bin", "opencode")); err != nil {
		t.Fatal(err)
	}
	hold := filepath.Join(root, ".hold-form")
	if err := os.WriteFile(hold, nil, 0600); err != nil {
		t.Fatal(err)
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
	_, q := awaitAnswer(t, w, sess.ID)
	id, path := openCodeForm(t, root)
	phone := legacyClient(t, home)
	item := openCodePhoneForm(phone, sess.ID, id)
	if a := item.Question.Answerable; a != nil && !*a {
		t.Fatal("the phone cannot answer the original form")
	}
	answer := openCodePhoneAnswer(sess.ID, item.ID)
	phone.send(harness.MethodAction, answer)
	for until := time.Now().Add(10 * time.Second); time.Now().Before(until); time.Sleep(10 * time.Millisecond) {
		if lines, _ := fakeapi.ReadLines(filepath.Join(root, ".form-posts"), 0); len(lines) != 0 {
			break
		}
	}
	checkOpenCodePost(t, root, path)
	restarted, _ := killAndRecover(t, home)
	if err := os.Remove(hold); err != nil {
		t.Fatal(err)
	}
	c, _ = openCodeChat(restarted, "queue", true)
	phone = legacyClient(t, home)
	restored := openCodePhoneForm(phone, sess.ID, id)
	if restored.ID != item.ID || restored.Question.Answerable == nil || *restored.Question.Answerable {
		t.Fatalf("restored question %s must stay in doubt: %+v", restored.ID, restored.Question)
	}

	// ReasonDoubt is internal. A version 1 client sees the result and
	// explanation, including when it retries against the original item.
	var got harness.ActionResult
	phone.must(harness.MethodAction, answer, &got)
	if got.Result != harness.ResultFailed || got.Message != "An earlier answer may have reached this question. Check the terminal" {
		t.Fatalf("replayed phone answer: %+v", got)
	}

	// The notification offer is made asynchronously after a two-second
	// grace period, measured from the restored question, not daemon start.
	settleKill(t, time.Now(), 3*time.Second)
	// A desktop command must also stop, even with the current revision.
	pending := requestNow(restarted, q.ID)
	if pending == nil || pending.ResponseMode != "terminal" {
		t.Fatalf("desktop after interrupted phone answer: %+v", pending)
	}
	cmd := answerFor(c, q, "desktop-after-phone")
	cmd.RequestRev = pending.Rev
	if got := commandPi(restarted, cmd); got.State != "refused" || got.Reason != "terminal_only" {
		t.Fatalf("desktop retry after phone POST: %+v", got)
	}
	var list struct{ Approvals []wire.Approval }
	phone.must(wire.MethodApprovalList, map[string]string{"sessionId": sess.ID}, &list)
	for _, a := range list.Approvals {
		if (a.Answerable == nil || *a.Answerable) && (a.AllowText || len(a.Options) != 0) {
			t.Fatalf("an approval offers another answer: %+v", a)
		}
	}
	checkOpenCodePost(t, root, path)
}

func openCodePhoneForm(phone *wsClient, session, form string) harness.Item {
	phone.t.Helper()
	for until := time.Now().Add(10 * time.Second); time.Now().Before(until); time.Sleep(20 * time.Millisecond) {
		var chat harness.OpenResult
		phone.must(harness.MethodOpen, map[string]string{"id": session}, &chat)
		for _, it := range chat.Items {
			if it.Question != nil && strings.HasPrefix(it.ID, form+"~") && len(it.Question.Answered) == 0 {
				return it
			}
		}
	}
	phone.t.Fatalf("the phone never saw pending form %s", form)
	return harness.Item{}
}

func openCodePhoneAnswer(session, target string) harness.ActionRequest {
	return harness.ActionRequest{
		Session: session, Action: harness.ActionAnswer, Target: target,
		Args: map[string]json.RawMessage{"answers": json.RawMessage(`{"q0":["Red"]}`)},
	}
}
