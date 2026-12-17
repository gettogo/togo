package engine

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/gettogo/togo/helper/internal/harness"
)

// A prompt let go of while an entry is on its way takes nothing more: let
// go of during the reading before the entry is typed, nothing is typed;
// let go of after it is typed, Enter does not go. A prompt opened since
// by another attach is left as it is.
func TestAPromptLetGoOfTakesNothingMore(t *testing.T) {
	t.Parallel()
	const entry = "neutral-entry 73"
	for _, c := range []struct {
		name     string
		atTyped  int
		reattach bool
		typed    int
	}{
		{"before typing, attached again", 0, true, 0},
		{"before typing", 0, false, 0},
		{"after typing, another prompt opened", 1, true, 1},
		{"after typing", 1, false, 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			b := loadFieldBox(t, "omp-move-prompt-cursor.ansi")
			r := newFieldRig(t, func(typed, enters int) []string {
				if enters > 0 {
					return []string{afterList}
				}
				if typed > 0 {
					return []string{b.draw(entry)}
				}
				return []string{b.draw("")}
			})
			first := r.attach(t)
			ctx := context.Background()
			read := r.e.cfg.StyledScreen
			done := false // set before the calls below, which read the screen too
			var second string
			r.e.cfg.StyledScreen = func(cx context.Context, id string) (string, error) {
				screen, err := read(cx, id)
				if typed, _ := r.counts(); typed == c.atTyped && !done {
					done = true
					func() {
						tok, _ := json.Marshal(first.Interaction)
						if _, err := r.e.Act(ctx, harness.ActionRequest{Session: r.id, Action: "terminal.release",
							Args: map[string]json.RawMessage{"interaction": tok}}); err != nil {
							t.Error(err)
						}
						switch {
						case c.reattach && c.atTyped == 0:
							second = r.attach(t).Interaction
						case c.reattach:
							// The field now holds text, which attach leaves to
							// the terminal: another prompt is opened directly.
							second = newToken()
							r.e.setMenu(r.id, &terminalMenu{token: second, prompt: true, panel: "Other"})
						}
					}()
				}
				return screen, err
			}
			res := inputAct(t, r, first.Interaction, entry, "")
			typed, enters := r.counts()
			if typed != c.typed || enters != 0 || res.Result == harness.ResultApplied {
				t.Errorf("typed %d, Enter %d, result %q; want %d typed and no Enter", typed, enters, res.Result, c.typed)
			}
			if c.reattach && r.e.menuOf(ctx, r.id, second) == nil {
				t.Error("the prompt attached since was let go of too")
			}
		})
	}
}

// A field after a mark, whose box title names it, replaced by a field
// labelled with the same words, is another field: nothing is typed.
func TestALabelLikeTheTitleIsAnotherField(t *testing.T) {
	t.Parallel()
	b := loadFieldBox(t, "omp-prompt.ansi")
	labelled := func(text string) string {
		return b.with(strings.Replace(b.fieldLine(text), "> ", "Neutral entry check: ", 1))
	}
	for _, when := range []string{"before typing", "after typing"} {
		t.Run(when, func(t *testing.T) {
			t.Parallel()
			r := newFieldRig(t, func(typed, enters int) []string {
				switch {
				case enters > 0:
					return []string{afterList}
				case typed > 0:
					return []string{labelled("abc")}
				case when == "before typing":
					return []string{b.draw(""), labelled("")}
				}
				return []string{b.draw("")}
			})
			_, typed, enters := r.answer(t, "abc")
			if enters != 0 || (when == "before typing" && typed != 0) {
				t.Errorf("typed %d, Enter %d; want no Enter", typed, enters)
			}
		})
	}
}

// Whether the field hides its text is decided on the reading that holds
// the whole entry, not on the first text drawn; a field that was seen to
// change ends the wait for good, while a reading with no box does not.
func TestTheReadingThatHoldsTheEntryDecides(t *testing.T) {
	t.Parallel()
	b := loadFieldBox(t, "omp-move-prompt-cursor.ansi")
	w := b.width
	marks := func(n int) string { return strings.Repeat("•", n) }
	long := unrepeated("m", w+30)
	for _, c := range []struct {
		name, entry string
		draws       []string
		enter       bool
	}{
		{"an entry beginning with an asterisk", "*abc", []string{b.draw("*"), b.draw("*abc")}, true},
		{"the last character shown, then masked", "xyz", []string{b.draw("••z"), b.draw(marks(3))}, true},
		{"the last character shown only", "xyz", []string{b.draw("••z")}, false},
		{"marks only, as text", "****", []string{b.draw("****")}, true},
		{"marks only, one more", "****", []string{b.draw("*****")}, false},
		{"masked long, one mark over the field", long, []string{b.draw(marks(w + 1))}, false},
		{"masked long, filling the field", long, []string{b.draw(marks(w))}, true},
		{"another field for a moment", "abc", []string{b.swapped("a"), b.draw("abc")}, false},
		{"moved for a moment", "abc", []string{b.moved("ab"), b.draw("abc")}, false},
		{"another menu for a moment", "abc", []string{b.otherMenu("ab"), b.draw("abc")}, false},
		{"no box for a moment", "abc", []string{b.draw("a"), "redrawing", b.draw("abc")}, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			r := newFieldRig(t, func(typed, enters int) []string {
				switch {
				case enters > 0:
					return []string{afterList}
				case typed > 0:
					return c.draws
				}
				return []string{b.draw("")}
			})
			_, typed, enters := r.answer(t, c.entry)
			if typed != 1 || (enters == 1) != c.enter || enters > 1 {
				t.Errorf("typed %d, Enter %d; want Enter %v", typed, enters, c.enter)
			}
		})
	}
}
