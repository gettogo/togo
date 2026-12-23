package e2ehost

import (
	"strings"
	"testing"
)

// typeAtDesk types a prompt into the agent's terminal once it can take one.
func typeAtDesk(t *testing.T, h *Host, id, text string) {
	t.Helper()
	waitUntil(t, "the composer footer", func() bool { return strings.Contains(paneText(t, h, id), "Build · stand-in") })
	h.api(t, "POST", "/agent/type", `{"session":"`+id+`","text":"`+text+`","enter":true}`)
}

// The first prompts are typed at the desk, in two sessions of one folder,
// before any app opened either. Each chat, opened after its turn ended,
// during it, or after a helper restart that followed it, shows its own
// conversation and not the other's, without another prompt.
func TestStandinOpenCodeDeskTurnBeforeTheFirstOpen(t *testing.T) {
	h, ended := startOpenCodeHost(t)
	running, restarted := h.newAgentSession(t, "opencode"), h.newAgentSession(t, "opencode")
	typeAtDesk(t, h, ended, "ended at the desk")
	typeAtDesk(t, h, restarted, "before the restart")
	for id, text := range map[string]string{ended: "Echo: ended at the desk", restarted: "Echo: before the restart"} {
		waitUntil(t, "the terminal shows "+text, func() bool { return strings.Contains(paneText(t, h, id), text) })
	}
	typeAtDesk(t, h, running, "SLOW 5")

	c := appConnection(t, h)
	waitUntil(t, "the running turn's prompt", func() bool {
		items := chat(t, c, running)
		return holds(items, "user", "SLOW 5") != nil && turnRunning(items)
	})
	waitUntil(t, "the ended turn", func() bool {
		items := chat(t, c, ended)
		return holds(items, "user", "ended at the desk") != nil && holds(items, "assistant", "Echo: ended at the desk") != nil
	})
	waitUntil(t, "the running turn's reply", func() bool {
		items := chat(t, c, running)
		text, partial, ok := assistantText(items)
		return ok && !partial && text != "" && !turnRunning(items)
	})

	h.api(t, "POST", "/helper/restart", "")
	c = appConnection(t, h)
	waitUntil(t, "the turn from before the restart", func() bool {
		items := chat(t, c, restarted)
		return holds(items, "user", "before the restart") != nil && holds(items, "assistant", "Echo: before the restart") != nil
	})
	for _, id := range []string{ended, running, restarted} {
		waitUntil(t, "one prompt in each chat", func() bool {
			prompts := 0
			for _, it := range chat(t, c, id) {
				if it.User != nil {
					prompts++
				}
			}
			return prompts == 1
		})
	}
}
