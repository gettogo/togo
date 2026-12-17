package engine

import "testing"

// The engine's sends press Enter only on the last prompt row: the typed
// text on a row with another prompt row under it stands in an echo, and
// Enter would send what that row holds. A command's own completion list
// is the one thing that may stand under the line (see the popup tests).
func TestEnterOnlyOnLastPromptRow(t *testing.T) {
	for _, which := range []string{"ompEcho", "genericEcho", "genericSentence"} {
		t.Run(which, func(t *testing.T) {
			const id = "s_faketest11"
			p := &inputPane{}
			makeEngine := newInputEngine
			if which != "ompEcho" {
				makeEngine = newGenericEngine
			}
			e := makeEngine(t, id, p)
			s, err := e.session(t.Context(), id)
			if err != nil {
				t.Fatal(err)
			}
			if which != "ompEcho" {
				// A later input line, even one whose words name the
				// command, is not the command's list.
				p.idle = "> Enter to send"
				p.holding = "> /login anthropic\nLogin requested\n> desk draft"
				if which == "genericSentence" {
					p.holding = "> /login anthropic\nLogin requested\n> describe login failure"
				}
				err = e.genericSubmit(t.Context(), s, "/login anthropic")
			} else {
				p.idle = "╰─"
				// The pane draws the typed text where the line stood.
				p.holding = "╰─ /login anthropic\n╰─ other"
				check := e.typedCheck(t.Context(), s, "review")
				err = e.typeOverSuggestion(t.Context(), s, "review", check)
			}
			if p.enters > 0 {
				t.Errorf("Enter pressed: %v, err=%v", p.keys, err)
			}
		})
	}
}
