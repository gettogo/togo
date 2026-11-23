package e2ehost

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/gettogo/togo/helper/internal/standin"
	"github.com/gettogo/togo/helper/internal/standin/answers"
)

// startOpenCodeHost starts a host whose bin folder links the stand-in as
// opencode, and creates an opencode session through the staged helper.
func startOpenCodeHost(t *testing.T) (*Host, string) {
	t.Helper()
	return startOpenCodeHostOpts(t, Options{})
}

func startOpenCodeHostOpts(t *testing.T, opt Options) (*Host, string) {
	t.Helper()
	opt.StandinBin = buildCommand(t, "togo-standin")
	h, _ := startHostOpts(t, opt)
	out := h.api(t, "POST", "/session", `{"agent":"opencode","name":"standin opencode"}`)
	var id string
	json.Unmarshal(out["id"], &id)
	if !strings.HasPrefix(id, "s_") {
		t.Fatalf("session id = %q", id)
	}
	return h, id
}

type pendingApproval struct {
	RequestID string `json:"requestId"`
	Title     string `json:"title"`
	Source    string `json:"source"`
	Options   []struct {
		N     int    `json:"n"`
		Label string `json:"label"`
		Role  string `json:"role"`
	} `json:"options"`
}

func pending(c *rpcOverSSH, id string) []pendingApproval {
	var res struct {
		Approvals []pendingApproval `json:"approvals"`
	}
	c.call("approval.list", map[string]any{"sessionId": id}, &res)
	return res.Approvals
}

// waitPending waits for the session's one pending approval or question.
func waitPending(t *testing.T, c *rpcOverSSH, id string) pendingApproval {
	t.Helper()
	var got pendingApproval
	waitUntil(t, "a pending approval", func() bool {
		if p := pending(c, id); len(p) == 1 {
			got = p[0]
			return true
		}
		return false
	})
	return got
}

func send(c *rpcOverSSH, id, text string) {
	var sent json.RawMessage
	c.call("harness.send", map[string]any{"id": id, "text": text}, &sent)
}

func answerTo(c *rpcOverSSH, requestID, decision string) {
	var res json.RawMessage
	c.call("approval.answer", map[string]any{"requestId": requestID, "decision": decision}, &res)
}

func getAnswers(t *testing.T, h *Host, id string) []answers.Answer {
	t.Helper()
	var got []answers.Answer
	json.Unmarshal(h.api(t, "GET", "/agent/answers?session="+id, "")["answers"], &got)
	return got
}

// The helper takes the stand-in for OpenCode 2.x: it checks the version, starts
// `opencode serve` with a password and the terminal against it, and reads the
// chat from the server.
func TestStandinOpenCodeIsTreatedAsOpenCode2(t *testing.T) {
	h, id := startOpenCodeHost(t)
	c := appConnection(t, h)
	var listed struct {
		Sessions []struct{ ID, Agent string } `json:"sessions"`
	}
	c.call("session.list", map[string]any{}, &listed)
	if len(listed.Sessions) != 1 || listed.Sessions[0].Agent != "opencode" {
		t.Fatalf("sessions = %+v", listed.Sessions)
	}
	var d struct {
		Adapter struct {
			ID             string `json:"id"`
			HarnessVersion string `json:"harnessVersion"`
		} `json:"adapter"`
		Capabilities []string `json:"capabilities"`
	}
	c.call("harness.describe", map[string]any{"id": id}, &d)
	if d.Adapter.ID != "opencode2" || d.Adapter.HarnessVersion != standin.OpenCodeVersion {
		t.Errorf("adapter = %+v, want opencode2 %s", d.Adapter, standin.OpenCodeVersion)
	}
	for _, want := range []string{"chat", "needs.approvals", "needs.questions"} {
		if !slices.Contains(d.Capabilities, want) {
			t.Errorf("capabilities %v lack %s", d.Capabilities, want)
		}
	}
}

func TestStandinOpenCodeAnswersAPromptSentByThePhone(t *testing.T) {
	h, id := startOpenCodeHost(t)
	c := appConnection(t, h)
	chat(t, c, id)
	send(c, id, "hello opencode")
	var items []chatItem
	waitUntil(t, "the chat holds the prompt and the echo", func() bool {
		items = chat(t, c, id)
		return holds(items, "user", "hello opencode") != nil && holds(items, "assistant", "Echo: hello opencode") != nil
	})
	if u := holds(items, "user", "hello opencode"); u.User.Source != "phone" {
		t.Errorf("the prompt's source is %q, want phone", u.User.Source)
	}
	waitUntil(t, "the turn ends", func() bool { return !turnRunning(chat(t, c, id)) })
}

// RUN: raises a permission the helper lists as an approval. Approve and
// deny reach the agent as OpenCode's own once and reject; the stand-in's
// reply and the control endpoint both say which it was.
func TestStandinOpenCodePermission(t *testing.T) {
	for _, tc := range []struct{ decision, received, recorded string }{
		{"approve", "once", "allow"},
		{"deny", "reject", "deny"},
	} {
		t.Run(tc.decision, func(t *testing.T) {
			h, id := startOpenCodeHost(t)
			c := appConnection(t, h)
			chat(t, c, id)
			send(c, id, "RUN: ls")
			p := waitPending(t, c, id)
			if p.Title != "Allow shell: ls" || len(p.Options) != 2 || p.Options[0].Role != "approve" || p.Options[1].Role != "deny" {
				t.Fatalf("approval = %+v", p)
			}
			if got := getAnswers(t, h, id); len(got) != 0 {
				t.Fatalf("answers before answering = %+v", got)
			}
			if holds(chat(t, c, id), "assistant", "Answered: "+tc.received) != nil {
				t.Fatal("the agent went on before it was answered")
			}
			answerTo(c, p.RequestID, tc.decision)
			waitUntil(t, "the reply names the answer", func() bool {
				return holds(chat(t, c, id), "assistant", "Answered: "+tc.received) != nil
			})
			waitUntil(t, "the approval is gone", func() bool { return len(pending(c, id)) == 0 })
			waitUntil(t, "the turn ends", func() bool { return !turnRunning(chat(t, c, id)) })
			got := getAnswers(t, h, id)
			if len(got) != 1 || got[0].Kind != "permission" || got[0].Prompt != "ls" || got[0].Answer != tc.received || got[0].Decision != tc.recorded {
				t.Errorf("answers = %+v", got)
			}
		})
	}
}

// ASK raises a question with options; the option the phone picks is what
// the agent receives.
func TestStandinOpenCodeQuestion(t *testing.T) {
	h, id := startOpenCodeHost(t)
	c := appConnection(t, h)
	chat(t, c, id)
	send(c, id, "ASK Which color?")
	p := waitPending(t, c, id)
	if p.Title != "Which color?" || len(p.Options) != 2 || p.Options[0].Label != "Red" || p.Options[1].Label != "Blue" {
		t.Fatalf("question = %+v", p)
	}
	answerTo(c, p.RequestID, "option:2")
	waitUntil(t, "the reply names the answer", func() bool { return holds(chat(t, c, id), "assistant", "Answered: Blue") != nil })
	waitUntil(t, "the question is gone", func() bool { return len(pending(c, id)) == 0 })
	got := getAnswers(t, h, id)
	if len(got) != 1 || got[0].Kind != "question" || got[0].Prompt != "Which color?" || got[0].Answer != "Blue" || got[0].Decision != "" {
		t.Errorf("answers = %+v", got)
	}
}

// The agent's server and terminal outlive a helper restart; the chat is
// still there, and a new prompt is answered.
func TestStandinOpenCodeChatSurvivesAHelperRestart(t *testing.T) {
	h, id := startOpenCodeHost(t)
	c := appConnection(t, h)
	chat(t, c, id)
	send(c, id, "before the restart")
	waitUntil(t, "the first echo", func() bool { return holds(chat(t, c, id), "assistant", "Echo: before the restart") != nil })

	h.api(t, "POST", "/helper/restart", "")

	c2 := appConnection(t, h)
	waitUntil(t, "the chat holds both after the restart", func() bool {
		items := chat(t, c2, id)
		return holds(items, "user", "before the restart") != nil && holds(items, "assistant", "Echo: before the restart") != nil
	})
	send(c2, id, "after the restart")
	waitUntil(t, "the second echo", func() bool { return holds(chat(t, c2, id), "assistant", "Echo: after the restart") != nil })
}

// PRINT typed at the desk fills the pane without a prompt from the phone.
func TestStandinOpenCodePrintFillsThePane(t *testing.T) {
	h, id := startOpenCodeHost(t)
	c := appConnection(t, h)
	chat(t, c, id)
	waitUntil(t, "the composer footer", func() bool { return strings.Contains(paneText(t, h, id), "Build · stand-in") })
	h.api(t, "POST", "/agent/type", `{"session":"`+id+`","text":"PRINT 80","enter":true}`)
	waitUntil(t, "the printed lines", func() bool {
		text := paneText(t, h, id)
		return strings.Contains(text, "line 80") && strings.Contains(text, "Printed 80 lines")
	})
}

// The agent's server is a process of its own that outlives the helper, as the
// real one does; stopping the host must end it with the rest of the sandbox.
func TestStopEndsTheAgentServer(t *testing.T) {
	h, id := startOpenCodeHost(t)
	c := appConnection(t, h)
	chat(t, c, id)
	if got := processesStartedFrom(h.stage.BinDir); len(got) == 0 {
		t.Fatal("no stand-in process runs in the sandbox, so the test proves nothing")
	}
	h.Stop()
	waitUntil(t, "no process of the sandbox is left", func() bool { return len(processesStartedFrom(h.stage.BinDir)) == 0 })
}

// A stand-in session shows neutral model names in the model picker: the
// stand-in's own model is the current one, and nothing of the recordings'
// model (their provider and model names) reaches the app.
func TestStandinSessionsShowNeutralModelNames(t *testing.T) {
	for _, agent := range []string{"opencode", "omp"} {
		t.Run(agent, func(t *testing.T) {
			var h *Host
			var id string
			if agent == "opencode" {
				h, id = startOpenCodeHost(t)
			} else {
				h, id = startOMPHost(t)
			}
			c := appConnection(t, h)
			chat(t, c, id)
			var sent json.RawMessage
			c.call("harness.send", map[string]any{"id": id, "text": "hello standin"}, &sent)
			waitUntil(t, "the chat holds the echo", func() bool {
				return holds(chat(t, c, id), "assistant", "Echo: hello standin") != nil
			})
			var screen json.RawMessage
			c.call("harness.screen", map[string]any{"id": id, "screen": "model"}, &screen)
			got := string(screen)
			expected := []string{standin.ModelProvider, standin.ModelID, standin.ModelName}
			if agent == "opencode" {
				expected = append(expected, "standin-2", "Stand-in Alternate")
			}
			for _, want := range expected {
				if !strings.Contains(got, want) {
					t.Errorf("model screen lacks %q: %s", want, got)
				}
			}
			for _, bad := range []string{"qwen", "local/", "llama"} {
				if strings.Contains(strings.ToLower(got), bad) {
					t.Errorf("model screen holds %q: %s", bad, got)
				}
			}
		})
	}
}
