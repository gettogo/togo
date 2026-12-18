package engine

import (
	"errors"
	"testing"

	"github.com/gettogo/togo/helper/internal/harness"
)

// The engine's sends press Enter only on the last prompt row: the typed
// text on a row with another prompt row under it stands in an echo, and
// Enter would send what that row holds. A command's own completion list
// is the one thing that may stand under the line (see the popup tests).
func TestEnterOnlyOnLastPromptRow(t *testing.T) {
	for _, which := range []string{"ompEcho", "genericEcho", "genericSentence", "genericModal", "genericContinuation"} {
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
				switch which {
				case "genericSentence":
					p.holding = "> /login anthropic\nLogin requested\n> describe login failure"
				case "genericModal":
					p.holding = "> /login anthropic\nUpdate available\n[Confirm] [Cancel]"
				case "genericContinuation":
					p.holding = "> /login anthropic\n  then apply"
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

// Text that is not a command has no list under its line: whatever the
// agent drew there after typing (a draft's further row, a modal) holds
// Enter back. Nor is Enter pressed again over a modal standing above
// the line. A list that stays open after the dismiss keys leaves the
// text typed in the line, and says so, so a queue does not type it again.
func TestEnterOnlyOnTheTypedPrompt(t *testing.T) {
	for _, which := range []string{"continuationUnder", "modalUnder", "retryUnderModal", "retryListStays"} {
		t.Run(which, func(t *testing.T) {
			const id = "s_faketest12"
			p := &inputPane{}
			e := newInputEngine(t, id, p)
			s, err := e.session(t.Context(), id)
			if err != nil {
				t.Fatal(err)
			}
			p.idle = "╰─"
			p.holding = "╰─ /login anthropic"
			check := e.typedCheck(t.Context(), s, "review")
			switch which {
			case "continuationUnder":
				p.holding += "\n  then apply"
				err = e.typeOverSuggestion(t.Context(), s, "review", check)
			case "modalUnder":
				p.holding += "\nUpdate available\n[Confirm] [Cancel]"
				err = e.typeOverSuggestion(t.Context(), s, "review", check)
			case "retryUnderModal":
				p.state, p.text = "text", "review"
				p.holding = "Update available\n[Confirm] [Cancel]\n" + p.holding
				err = e.confirmSubmit(t.Context(), s, "review", check)
			case "retryListStays":
				p.state, p.text = "text", "review"
				p.holding += "\n  another completion"
				err = e.confirmSubmit(t.Context(), s, "review", check)
				if fb, ok := errors.AsType[*harness.FallbackError](err); !ok || !fb.Typed {
					t.Errorf("err = %v; want a fallback saying the text is still typed", err)
				}
			}
			if p.enters > 0 {
				t.Errorf("Enter pressed: %v, err=%v", p.keys, err)
			}
		})
	}
}

// A row of digits has no words to compare with the earlier screen.
// Both the initial command and a repeated Enter must still check it.
func TestDismissDoesNotAuthorizeAnExtraRow(t *testing.T) {
	for _, retry := range []bool{false, true} {
		const id = "s_faketest13"
		p := &inputPane{}
		e := newInputEngine(t, id, p)
		s, err := e.session(t.Context(), id)
		if err != nil {
			t.Fatal(err)
		}
		p.idle, p.holding = "╰─", "╰─ /login anthropic\n  42"
		const text = "/login anthropic"
		check := e.typedCheck(t.Context(), s, text)
		if retry {
			p.state, p.text = "text", text
			err = e.confirmSubmit(t.Context(), s, text, check)
		} else {
			err = e.typeChecked(t.Context(), s, text, true)
		}
		if fb, ok := errors.AsType[*harness.FallbackError](err); !ok || !fb.Typed || p.enters != 0 {
			t.Errorf("retry=%t: keys=%v err=%v, want typed without Enter", retry, p.keys, err)
		}
	}
}
