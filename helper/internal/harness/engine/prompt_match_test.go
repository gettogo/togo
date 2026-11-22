package engine

import (
	"context"
	"testing"

	"github.com/gettogo/togo/helper/internal/harness"
)

// OMP and Pi change the text of a prompt before they record it: a tab
// becomes four spaces, a carriage return a line feed, control characters
// are dropped, and the text is trimmed. The record is still the phone's
// prompt, and the chat keeps showing what the phone sent. The record
// shapes are those of the recorded OMP session (a user message with one
// text part); no recorded prompt holds a tab, so the changed text is built
// from the normalisation in pi-tui's editor.
var recordedAsChanged = []struct{ name, sent, recorded string }{
	{"tab as four spaces", "all:\n\tgo build ./...", "all:\n    go build ./..."},
	{"CRLF as LF", "first line\r\nsecond line", "first line\nsecond line"},
	{"CR as LF", "first line\rsecond line", "first line\nsecond line"},
	{"dropped control character", "run it\x1b now\x07", "run it now"},
	{"trailing spaces", "fix the test   \nthen the docs  ", "fix the test\nthen the docs"},
	{"tab inside a line", "a\tb\tc", "a    b    c"},
}

func TestPromptRecordedWithChangedTextShowsOnce(t *testing.T) {
	for _, early := range []bool{false, true} {
		for i, c := range recordedAsChanged {
			id := "s_promptmatch" + string(rune('a'+i))
			if early {
				id += "e"
			}
			t.Run(c.name, func(t *testing.T) {
				e, pane := newRecordEngine(t, id)
				pane.early = early
				var r harness.SendResult
				if early {
					r = sendNow(t, e, id, c.sent)
				} else {
					r = sendNow(t, e, id, c.sent)
					pane.record(id, c.recorded)
				}
				waitUntil(t, func() bool { return pane.hasRenamed(id, "agent-1") })
				var users []harness.Item
				for _, it := range allItems(e, id) {
					if it.Kind == harness.KindUser && it.User != nil {
						users = append(users, it)
					}
				}
				if len(users) != 1 || users[0].ID != r.Item.ID || users[0].User.Source != "phone" {
					t.Fatalf("prompts = %+v, sent %+v", users, r.Item)
				}
				if users[0].User.Text != c.sent && users[0].User.Text != trimmedSent(c.sent) {
					t.Fatalf("shown %q, phone sent %q", users[0].User.Text, c.sent)
				}
				// The record read again keeps the phone's text.
				deliver(id, map[string]any{"items": []harness.Item{{ID: "agent-1", TurnID: "agent-1", Kind: harness.KindUser, User: &harness.UserBody{Text: c.recorded}}}})
				deliver(id, map[string]any{"items": []harness.Item{{ID: "a-reply", Kind: harness.KindAssistant, Assistant: &harness.TextBody{Text: "ok"}}}})
				waitUntil(t, func() bool { _, ok := e.log.Get(id, "a-reply"); return ok })
				n := 0
				for _, it := range allItems(e, id) {
					if it.Kind == harness.KindUser {
						n++
						if it.User.Text != users[0].User.Text {
							t.Fatalf("after replay shown %q, was %q", it.User.Text, users[0].User.Text)
						}
					}
				}
				if n != 1 {
					t.Fatalf("after replay %d prompts", n)
				}
			})
		}
	}
}

func trimmedSent(s string) string {
	for len(s) > 0 && (s[len(s)-1] == ' ' || s[len(s)-1] == '\n') {
		s = s[:len(s)-1]
	}
	return s
}

// The wait that confirms a send through the agent's input (OpenCode 1.x,
// Kilo Code) ends on the same match, so a prompt the agent changed is
// confirmed, not reported as not taken.
func TestChangedRecordConfirmsPendingPrompt(t *testing.T) {
	const id = "s_promptmatchconf"
	e, pane := newRecordEngine(t, id)
	s, err := e.session(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	s.pendPhoneLocked("phone-1", "make:\n\tgcc -o a a.c", nil)
	s.mu.Unlock()
	pane.record(id, "make:\n    gcc -o a a.c")
	waitUntil(t, func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.matchedLocked("phone-1")
	})
}

// A prompt the agent records that is not the phone's stays the desk's.
func TestDifferentRecordIsNotPaired(t *testing.T) {
	const id = "s_promptmatchdiff"
	e, pane := newRecordEngine(t, id)
	sendNow(t, e, id, "all:\n\tgo build")
	pane.record(id, "all:\n    go test")
	waitUntil(t, func() bool {
		return pane.hasRenamed(id, "agent-1") || func() bool { _, ok := e.log.Get(id, "agent-1"); return ok }()
	})
	var phone, desk int
	for _, it := range allItems(e, id) {
		if it.Kind == harness.KindUser {
			if it.User.Source == "phone" {
				phone++
			} else {
				desk++
			}
		}
	}
	if phone != 1 || desk != 1 {
		t.Fatalf("phone %d, desk %d", phone, desk)
	}
}

// Two phone prompts that differ only in spacing are two prompts: each
// record takes its own, the exact words first.
func TestPromptsDifferingInSpacingBothShow(t *testing.T) {
	const id = "s_promptmatchspace"
	e, pane := newRecordEngine(t, id)
	a := sendNow(t, e, id, "a  b")
	b := sendNow(t, e, id, "a b")
	// The agent's records arrive in the other order.
	pane.record(id, "a b")
	pane.record(id, "a  b")
	waitUntil(t, func() bool { return pane.hasRenamed(id, "agent-1") && pane.hasRenamed(id, "agent-2") })
	got := map[string]string{}
	for _, it := range allItems(e, id) {
		if it.Kind == harness.KindUser {
			got[it.ID] = it.User.Text + "|" + it.User.Source
		}
	}
	if len(got) != 2 || got[a.Item.ID] != "a  b|phone" || got[b.Item.ID] != "a b|phone" {
		t.Fatalf("prompts = %v (sent %s, %s)", got, a.Item.ID, b.Item.ID)
	}
}
