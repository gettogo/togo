package e2ehost

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/gettogo/togo/helper/internal/standin"
)

// startOMPHost starts a host whose bin folder links the stand-in as omp, and
// returns it with an app-style connection (serve over SSH) already open.
func startOMPHost(t *testing.T) (*Host, string) {
	t.Helper()
	h, _ := startHostWith(t, buildCommand(t, "togo-standin"))
	out := h.api(t, "POST", "/session", `{"agent":"omp","name":"standin omp"}`)
	var id string
	json.Unmarshal(out["id"], &id)
	if !strings.HasPrefix(id, "s_") {
		t.Fatalf("session id = %q", id)
	}
	return h, id
}

type chatItem struct {
	ID   string `json:"id"`
	Seq  int    `json:"seq"`
	Kind string `json:"kind"`
	User *struct {
		Text   string `json:"text"`
		Source string `json:"source"`
	} `json:"user"`
	Assistant *struct {
		Text    string `json:"text"`
		Partial bool   `json:"partial"`
	} `json:"assistant"`
	Thinking *struct {
		Text string `json:"text"`
	} `json:"thinking"`
	Tool *struct {
		Name   string `json:"name"`
		State  string `json:"state"`
		Output string `json:"output"`
		Title  string `json:"title"`
	} `json:"tool"`
	Turn *struct {
		State string `json:"state"`
	} `json:"turn"`
}

// chat reads the session's conversation the way the app opens it.
func chat(t *testing.T, c *rpcOverSSH, id string) []chatItem {
	t.Helper()
	var res struct {
		Items []chatItem `json:"items"`
	}
	c.call("harness.open", map[string]any{"id": id}, &res)
	return res.Items
}

func holds(items []chatItem, kind, text string) *chatItem {
	for i, it := range items {
		switch {
		case kind == "user" && it.User != nil && it.User.Text == text:
			return &items[i]
		case kind == "assistant" && it.Assistant != nil && it.Assistant.Text == text && !it.Assistant.Partial:
			return &items[i]
		}
	}
	return nil
}

func turnRunning(items []chatItem) bool {
	for _, it := range items {
		if it.Turn != nil && it.Turn.State == "running" {
			return true
		}
	}
	return false
}

func appConnection(t *testing.T, h *Host) *rpcOverSSH {
	t.Helper()
	c := openServe(t, h.sshDial(t))
	c.hello()
	return c
}

func TestStandinLinksUnderAgentNames(t *testing.T) {
	h, _ := startHostWith(t, buildCommand(t, "togo-standin"))
	for _, name := range standin.Agents {
		link := filepath.Join(h.stage.BinDir, name)
		if target, err := os.Readlink(link); err != nil || filepath.Base(target) != "togo-standin" {
			t.Errorf("%s: link %q, %v", name, target, err)
		}
	}
	if !slices.Equal(standin.Agents, standinAgents) {
		t.Errorf("host links %v, the stand-in runs as %v", standinAgents, standin.Agents)
	}
	// Run the way the helper checks an agent's version: through the staged PATH.
	cl := h.sshDial(t)
	out, _, code := run(t, cl, "omp --version", "")
	if code != 0 || out != "omp/"+standin.OMPVersion+"\n" {
		t.Errorf("omp --version = %q status %d", out, code)
	}
}

func TestStandinOMPAnswersAPromptSentByThePhone(t *testing.T) {
	h, id := startOMPHost(t)
	c := appConnection(t, h)
	// The helper started the stand-in as the omp agent.
	var listed struct {
		Sessions []struct{ ID, Agent string } `json:"sessions"`
	}
	c.call("session.list", map[string]any{}, &listed)
	if len(listed.Sessions) != 1 || listed.Sessions[0].Agent != "omp" {
		t.Fatalf("sessions = %+v", listed.Sessions)
	}
	chat(t, c, id)

	var sent json.RawMessage
	c.call("harness.send", map[string]any{"id": id, "text": "hello standin"}, &sent)

	var items []chatItem
	waitUntil(t, "the chat holds the prompt and the echo", func() bool {
		items = chat(t, c, id)
		return holds(items, "user", "hello standin") != nil && holds(items, "assistant", "Echo: hello standin") != nil
	})
	if u := holds(items, "user", "hello standin"); u.User.Source != "phone" {
		t.Errorf("the prompt's source is %q, want phone", u.User.Source)
	}
	waitUntil(t, "the turn ends", func() bool { return !turnRunning(chat(t, c, id)) })
}

func TestStandinOMPShowsWorkingThenDone(t *testing.T) {
	h, id := startOMPHost(t)
	c := appConnection(t, h)
	chat(t, c, id)
	var sent json.RawMessage
	c.call("harness.send", map[string]any{"id": id, "text": "SLOW 3"}, &sent)
	waitUntil(t, "a running turn", func() bool { return turnRunning(chat(t, c, id)) })
	if holds(chat(t, c, id), "assistant", "Echo: SLOW 3") != nil {
		t.Error("the reply came before the delay")
	}
	waitUntil(t, "the reply", func() bool { return holds(chat(t, c, id), "assistant", "Echo: SLOW 3") != nil })
	waitUntil(t, "the turn ends", func() bool { return !turnRunning(chat(t, c, id)) })
}

func TestStandinOMPChatSurvivesAHelperRestart(t *testing.T) {
	h, id := startOMPHost(t)
	c := appConnection(t, h)
	chat(t, c, id)
	var sent json.RawMessage
	c.call("harness.send", map[string]any{"id": id, "text": "before the restart"}, &sent)
	waitUntil(t, "the first echo", func() bool { return holds(chat(t, c, id), "assistant", "Echo: before the restart") != nil })

	h.api(t, "POST", "/helper/restart", "")

	c2 := appConnection(t, h)
	waitUntil(t, "the chat holds both after the restart", func() bool {
		items := chat(t, c2, id)
		return holds(items, "user", "before the restart") != nil && holds(items, "assistant", "Echo: before the restart") != nil
	})
	c2.call("harness.send", map[string]any{"id": id, "text": "after the restart"}, &sent)
	waitUntil(t, "the second echo", func() bool { return holds(chat(t, c2, id), "assistant", "Echo: after the restart") != nil })
}

func TestAgentTypeIsTheDesk(t *testing.T) {
	h, id := startOMPHost(t)
	c := appConnection(t, h)
	chat(t, c, id)
	// Wait for the stand-in's input line before typing into it.
	waitUntil(t, "the stand-in's input line", func() bool {
		out := h.api(t, "GET", "/pane?session="+id, "")
		var text string
		json.Unmarshal(out["text"], &text)
		return strings.Contains(text, "╰─")
	})
	h.api(t, "POST", "/agent/type", `{"session":"`+id+`","text":"from the desk","enter":true}`)
	var items []chatItem
	waitUntil(t, "the desk prompt and its echo", func() bool {
		items = chat(t, c, id)
		return holds(items, "user", "from the desk") != nil && holds(items, "assistant", "Echo: from the desk") != nil
	})
	// The omp mapper tags only the phone's prompts; one typed at the desk is
	// "unknown" in the history.
	if u := holds(items, "user", "from the desk"); u.User.Source != "unknown" {
		t.Errorf("the prompt's source is %q, want unknown", u.User.Source)
	}

	// PRINT fills the pane; /pane shows the newest lines.
	h.api(t, "POST", "/agent/type", `{"session":"`+id+`","text":"PRINT 80","enter":true}`)
	waitUntil(t, "the printed lines in the pane", func() bool {
		var text string
		json.Unmarshal(h.api(t, "GET", "/pane?session="+id, "")["text"], &text)
		return strings.Contains(text, "line 80") && strings.Contains(text, "Printed 80 lines")
	})
	for _, bad := range []string{`{"session":"-x","text":"a"}`, `{"session":"s_aaaaaaaaaa","text":"a"}`, `{"session":"` + id + `","text":"a\u0000b"}`} {
		if status, _ := h.ctlDo(t, "POST", "/agent/type", bad, h.contract.Control.Token); status < 400 {
			t.Errorf("POST /agent/type %s = %d, want an error", bad, status)
		}
	}
}
