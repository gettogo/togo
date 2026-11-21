package codex

import (
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/e2e/support"
	"github.com/gettogo/togo/helper/internal/harness/enginetest"
	"github.com/gettogo/togo/helper/internal/harness/sessiongen"
)

func TestReplayedDeskPromptDoesNotClaimPhoneSend(t *testing.T) {
	c := codexStart(t, 95, nil, sessiongen.Turn{Say: 20})
	old := support.SettleUntil(c.r, 1)
	c.joined(t)
	const text = "Reply with the word ok"
	c.add(t, sessiongen.Turn{New: true, Prompt: text, Say: 10})
	desk := c.r.SettleUntil(30*time.Second, func(st enginetest.State) bool {
		return st.Epoch != old.Epoch && len(promptsOn(st, text)) == 1 && !st.Mission.Summary.Working
	})
	deskPrompt := promptsOn(desk, text)[0]
	c.r.Term.OnSubmit = func(prompt string) {
		before := len(c.r.Sub.Notes())
		// Let the same desk record replay after the helper has noted the
		// send and before Codex records the new prompt.
		c.s.DropConns()
		c.r.SettleUntil(30*time.Second, func(_ enginetest.State) bool {
			for _, note := range c.r.Sub.Notes()[before:] {
				if note.Kind == harness.NoteReset && note.Reason == "history" {
					return true
				}
			}
			return false
		})
		c.add(t, sessiongen.Turn{Prompt: prompt, Say: 12})
	}
	sent, err := c.r.Send(text, harness.SendNow)
	if err != nil {
		t.Fatal(err)
	}
	final := c.r.SettleUntil(30*time.Second, func(st enginetest.State) bool {
		for _, it := range promptsOn(st, text) {
			if it.TurnID != "" && it.TurnID != deskPrompt.TurnID {
				return !st.Mission.Summary.Working
			}
		}
		return false
	})
	got := promptsOn(final, text)
	if final.Epoch != desk.Epoch {
		t.Fatal("reconnecting changed the conversation")
	}
	if len(got) != 2 || got[0].ID != deskPrompt.ID || got[0].User.Source != "unknown" ||
		got[1].ID != sent.Item.ID || got[1].User.Source != "phone" {
		for _, it := range got {
			t.Logf("prompt %s has source %s", it.ID, it.User.Source)
		}
		t.Fatalf("want the original desk prompt and the new phone prompt, got %d prompts", len(got))
	}
}
