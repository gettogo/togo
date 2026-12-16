package dispatch

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/gettogo/togo/helper/internal/harness/enginetest"
	"github.com/gettogo/togo/helper/internal/workspace/store"
)

// The desk replaces the draft after the paste appeared and before the
// final check. Even when the binding stays current, the draft is theirs.
func TestDraftReplacedBeforeEnter(t *testing.T) {
	for _, agent := range []string{"pi", "opencode", "claude"} {
		for _, phase := range []string{"submit", "withdraw", "command"} {
			t.Run(agent+"/"+phase, func(t *testing.T) {
				var r *rig
				switch agent {
				case "pi":
					r = newRig(t, false, nil)
				case "opencode":
					r = openCodeRig(t, new(cut))
				case "claude":
					r = claudeRig(t, false)
				}
				ctx := t.Context()
				text := "mine"
				if phase == "command" {
					text = "/help"
				}
				r.bind.check = func() {
					if r.Term.Line() != text {
						return
					}
					r.bind.check = nil
					if phase == "withdraw" {
						r.bind.b.Pending = 1
					}
					if err := r.Term.TypeKeys(ctx, r.ID, " desk"); err != nil {
						t.Fatal(err)
					}
				}
				rec, _, err := r.lane.Submit(ctx, "user", "one", "now", text)
				if !errors.Is(err, errEditor) || rec.State != "withdrawn" || rec.Reason != store.EditorFailure ||
					len(r.Term.Submitted()) != 0 || len(r.Term.KeysSent()) != 0 || r.Term.Line() != text+" desk" {
					t.Fatalf("state=%s reason=%s err=%v line=%q keys=%q", rec.State, rec.Reason, err, r.Term.Line(), r.Term.KeysSent())
				}
			})
		}
	}
}

// OpenCode shows only the number of lines, with a space it appends to
// the badge. A different paste can have both. Its record must still
// leave the receipt uncertain when the screen couldn't tell them apart.
func TestOpenCodeFoldedDraft(t *testing.T) {
	const text = "first\nsecond\nthird"
	const badge = "[Pasted ~3 lines]"
	for _, swap := range []string{"before backspace", "before enter", "same badge", "ours"} {
		t.Run(swap, func(t *testing.T) {
			r := openCodeRig(t, new(cut))
			ctx := t.Context()
			r.Term.OnPaste = func(string) {
				screen := openCodeScreen()
				screen.Rows[screen.Input] = screen.Prefix + badge
				screen.Text = badge + " " // tmux strips the space, the cursor counts it
				r.Term.Show(screen)
			}
			r.bind.check = func() {
				if swap == "before backspace" && r.Term.Line() == badge+" " || swap == "before enter" && r.Term.Line() == badge {
					r.bind.check = nil
					if err := r.Term.TypeKeys(ctx, r.ID, "desk"); err != nil {
						t.Fatal(err)
					}
				}
			}
			save := r.Term.OnSubmit
			r.Term.OnSubmit = func(got string) {
				if got != badge {
					t.Errorf("submitted %q", got)
				}
				if swap == "same badge" {
					save("other\nthree\nlines")
					return
				}
				save(text)
			}
			rec, _, err := r.lane.Submit(ctx, "user", "one", "now", text)
			keys := r.Term.KeysSent()
			switch swap {
			case "ours", "same badge":
				if !slices.Equal(keys, []string{"BSpace", "Enter"}) {
					t.Fatal(keys)
				}
				if swap == "same badge" {
					if !errors.Is(err, ErrUncertain) {
						t.Fatal(rec.State, err)
					}
					r.waitStatus(t, "one", "uncertain")
				} else {
					if err != nil {
						t.Fatal(rec.State, err)
					}
					r.waitStatus(t, "one", "applied")
				}
			default:
				var want []string
				if swap == "before enter" {
					want = []string{"BSpace"}
				}
				if !errors.Is(err, errEditor) || rec.State != "withdrawn" || !slices.Equal(keys, want) || len(r.Term.Submitted()) > 0 {
					t.Fatal(rec.State, err, keys)
				}
			}
		})
	}
}

// A fresh paste of the same size at the desk gets a different number.
func TestDraftReplacedByAnotherNumberedPaste(t *testing.T) {
	for _, agent := range []string{"pi", "claude"} {
		t.Run(agent, func(t *testing.T) {
			var r *rig
			var screen enginetest.Screen
			var first, next string
			if agent == "pi" {
				r = newRig(t, false, nil)
				screen = r.Term.MustCapture("harness/engine/testdata/input/pi-idle.ansi")
				screen.Input = len(screen.Rows) - 4
				first, next = "[paste #8 1010 chars]", "[paste #9 1010 chars]"
			} else {
				r = claudeRig(t, false)
				screen = r.Term.MustCapture("harness/engine/testdata/input/claude-suggested-prompt.ansi")
				first, next = "[Pasted text #8]", "[Pasted text #9]"
			}
			draw := func(badge string) {
				screen.Text = badge
				screen.Rows[screen.Input] = screen.Prefix + badge
				r.Term.Show(screen)
			}
			r.Term.OnPaste = func(string) { draw(first) }
			r.bind.check = func() {
				if r.Term.Line() == first {
					draw(next)
				}
			}
			rec, _, err := r.lane.Submit(t.Context(), "user", "one", "now", strings.Repeat("x", 1010))
			if !errors.Is(err, errEditor) || rec.State != "withdrawn" || len(r.Term.KeysSent()) != 0 || r.Term.Line() != next {
				t.Fatal(rec.State, err, r.Term.KeysSent(), r.Term.Line())
			}
		})
	}
}
