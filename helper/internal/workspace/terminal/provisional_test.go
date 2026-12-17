package terminal

import (
	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/engine"
	"testing"
)

// After a restart the session shows, provisionally, the one conversation
// its record had online. A new chat asks a question and writes text before
// it is named, in either order, with a status between: the text goes to the
// chat the name says, and so does the question.
func TestAnUnnamedChatAfterARestartWaitsForItsName(t *testing.T) {
	for _, which := range []string{"before", "after", "status"} {
		t.Run(which, func(t *testing.T) {
			dir := t.TempDir()
			l, items := liveTurn()
			opt := Options{Waiting: l.waiting, SourceEnd: atEnd}
			r := newRig(t, dir, opt)
			r.session("s1", "codex", "/w", 4)
			publishCodex(r, "s1", "n", 0, items...)
			r.close()
			l.set(true, engine.Waiting{Session: "s1"})
			r = newRig(t, dir, opt)
			defer r.close()
			r.session("s1", "codex", "/w", 9)
			blank := func() {
				publishCodex(r, "s1", "", 0, harness.Item{ID: "text", Kind: harness.KindAssistant, At: t0, Assistant: &harness.TextBody{Text: "only n2"}})
			}
			if which == "before" {
				blank()
			}
			q := question("q2", "turn-2")
			w := engine.Waiting{Session: "s1", Requests: []engine.WaitingRequest{{ID: "q2", Item: q}}}
			l.set(true, w)
			ahead(r)
			if which != "before" {
				blank()
			}
			if which == "status" {
				publishCodex(r, "s1", "", 0)
			}
			w.Conversation = "n2"
			w.Named = true
			l.set(true, w)
			publishCodex(r, "s1", "n2", 0, q)
			st := read(t, r.st)
			for id, ms := range st.messages {
				for _, m := range ms {
					if m.Item != nil && m.Item.Kind == harness.KindAssistant {
						want, err := r.st.ConversationByNative(t.Context(), "codex", "n2", "s1")
						old, _ := r.st.ConversationByNative(t.Context(), "codex", "n", "s1")
						t.Logf("assistant in %s, n=%s, n2=%s", id, old, want)
						if err != nil || id != want {
							t.Fatal("the text of the new chat went to another conversation")
						}
						for _, q := range st.requests {
							if q.State == "open" && q.ConversationID != want {
								t.Fatalf("its question is open in %s", q.ConversationID)
							}
						}
						return
					}
				}
			}
			t.Fatal("the text of the new chat is missing")
		})
	}
}
