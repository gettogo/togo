package session

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

const longLine = "Please look at the failing test in the session package and tell me why the reply is not shown on the screen after the paste, then propose the smallest change that makes it pass without touching the public interface or the wire shapes, and say which files you would edit."

func numbered(n int, format string) string {
	lines := make([]string, n)
	for i := range lines {
		lines[i] = fmt.Sprintf(format, i+1)
	}
	return strings.Join(lines, "\n")
}

// Text an agent's input wraps, folds into its badge or scrolls out of its
// editor still goes through, on recorded screens of each agent.
func TestLongTextStillEnters(t *testing.T) {
	fourteen := numbered(14, "line %d of a long pasted reply")
	two := "first line of the reply\nsecond line of the reply"
	for _, tc := range []struct{ agent, screens, text string }{
		{"claude", "claude-long", longLine},
		{"claude", "claude-fold", fourteen},
		{"omp", "omp-long", longLine},
		{"omp", "omp-two", two},
		{"omp", "omp-fold", fourteen},
		{"amp", "amp-fold", fourteen},
		{"vibe", "vibe-fold", fourteen},
		{"goose", "goose-two", two},
		{"cline", "cline-long", longLine},
		{"custom", "claude-fold", fourteen},
	} {
		before, after := typedScreens(t, tc.screens)
		f := &fakePane{screens: []string{before, after}}
		if err := f.reply(tc.agent, tc.text); err != nil {
			t.Errorf("%s on %s: %v", tc.agent, tc.screens, err)
		} else if got, want := lastCall(f), "keys Enter at 150ms"; got != want {
			t.Errorf("%s on %s: last call %q, want %q", tc.agent, tc.screens, got, want)
		}
	}
	// Pi's editor, as recorded for the engine: wrapped, folded, and
	// scrolled under the rule it writes "↑ 3 more" on.
	empty := readScreen(t, "harness/engine/testdata/pi-editor/empty.txt")
	filler := func(n int) string { return strings.TrimSpace(strings.Repeat("filler text ", n)) }
	for _, tc := range []struct{ screen, text string }{
		{"wrapped.txt", filler(17)},
		{"badge.txt", strings.Repeat("x", 1439)},
		{"up.txt", filler(60)},
	} {
		f := &fakePane{screens: []string{empty, readScreen(t, "harness/engine/testdata/pi-editor/"+tc.screen)}}
		if err := f.reply("pi", tc.text); err != nil {
			t.Errorf("pi on %s: %v", tc.screen, err)
		}
	}
}

// A badge counts only for the agent that draws it, and only with the count
// the pasted text gives. Text whose start an editor has scrolled away
// counts by the rows it still shows, four or more, each of them read.
func TestFoldSignsAreTheAgentsOwn(t *testing.T) {
	fourteen := numbered(14, "line %d of a long pasted reply")
	for _, tc := range []struct{ agent, screens, text, why string }{
		{"pi", "claude-fold", fourteen, "Claude Code's badge in a Pi pane"},
		{"claude", "omp-fold", fourteen, "omp's badge in a Claude Code pane"},
		{"goose", "vibe-fold", fourteen, "Vibe's badge in a Goose pane"},
		{"claude", "claude-fold", numbered(12, "line %d of a long pasted reply"), "a badge for 13 line breaks after a paste of 11"},
		{"omp", "omp-fold", numbered(9, "line %d of a long pasted reply"), "a box of 14 lines after a paste of 9"},
		{"vibe", "vibe-fold", fourteen + " and more", "a badge of 424 characters after a paste of 433"},
	} {
		before, after := typedScreens(t, tc.screens)
		if err := NewTypedCheck(tc.agent, before, tc.text).Verify(after); err == nil {
			t.Errorf("%s counts as the text shown", tc.why)
		}
	}
	empty := readScreen(t, "harness/engine/testdata/pi-editor/empty.txt")
	up := readScreen(t, "harness/engine/testdata/pi-editor/up.txt")
	text := strings.TrimSpace(strings.Repeat("filler text ", 60))
	if err := NewTypedCheck("pi", empty, "other words, then "+text[len(text)-40:]).Verify(up); err == nil {
		t.Error("a row under the editor's edge that is not the text's counts")
	}
	const edge = "────\n\n────"
	if err := NewTypedCheck("pi", edge, "a\nb\nc\nd\ne").Verify("────\nb\nc\nd\ne\n────"); err != nil {
		t.Errorf("four rows of the text under the editor's edge: %v", err)
	}
	if err := NewTypedCheck("pi", edge, "a\nb\nc\nd").Verify("────\nb\nc\nd\n────"); err == nil {
		t.Error("three rows of the text under the editor's edge count as the text")
	}
}

// A draft swapped into the line between the paste and Enter is not the
// typed reply, so no Enter follows it: one that reads otherwise, and one
// that ends the way the reply does.
func TestSwappedDraftNoEnter(t *testing.T) {
	for _, swapped := range []string{"> rm -rf build", "> rm -rf do-not-log-me", "> echo\n  do-not-log-me"} {
		f := &fakePane{screens: []string{
			"> ",
			"> do-not-log-me", // the reply as typed ...
			"> do-not-log-me", // ... still there before the settle's minimum,
			swapped,           // ... then swapped before Enter could follow
		}}
		err := f.reply("claude", "do-not-log-me")
		noEnter(t, f, err)
		if strings.Contains(err.Error(), "do-not-log-me") {
			t.Fatalf("the error quotes the typed text: %v", err)
		}
	}
	// A draft that ends like the reply from the first capture on.
	f := &fakePane{screens: []string{"> ", "> say do-not-log-me"}}
	if msg := noEnter(t, f, f.reply("claude", "do-not-log-me")); !strings.Contains(msg, "joined to other text") {
		t.Fatalf("message %q does not say the text is joined to other text", msg)
	}
}

// The typed text is matched in full after the input's own mark: a row that
// only ends with it, holds it, or cuts it short is not a match.
func TestSubstringIsNotMatch(t *testing.T) {
	shown := func(before, after, typed string) error { return NewTypedCheck("claude", before, typed).Shown(after) }
	for _, tc := range []struct{ name, before, after, typed string }{
		{"the whole line after the mark of the empty input", "> ", "> hi", "hi"},
		{"the whole line after a mark that showed a placeholder", `❯ Try "fix lint errors"`, "❯ hi", "hi"},
		{"the whole line in a frame", "╭──╮\n│ > │\n╰──╯", "╭──╮\n│ > hi │\n╰──╯", "hi"},
		{"the whole line on a row of its own", "────\n\n────", "────\nhi\n────", "hi"},
		{"the whole line wrapped over two rows", "> ", "> hi the\n  re", "hi there"},
		{"the line added to the draft that was there", "> draft", "> draft hi", "hi"},
		{"a second row like one that was there", "> hi\nok\n> ", "> hi\nok\n> hi", "hi"},
	} {
		if err := shown(tc.before, tc.after, tc.typed); err != nil {
			t.Errorf("%s is a match: %v", tc.name, err)
		}
	}
	for _, tc := range []struct{ name, before, after, typed string }{
		{"a longer row that merely holds the text", "> ", "> hi there", "hi"},
		{"a truncated row", "> ", "> hi", "hi there"},
		{"rows that are not one wrapped line", "> ", "> hi\n\n  there", "hi there"},
		{"a row with other words before the text", "> ", "> oh hi", "hi"},
		{"a row with other signs before the text", "> ", "> !! hi", "hi"},
		{"a dialog's option that ends with the text", "> ", "❯ 1. hi\n  2. no", "hi"},
		{"a row that read the same before", "> hi", "> hi", "hi"},
		{"a mark the screen before did not have", "> ", "$ hi", "hi"},
	} {
		if err := shown(tc.before, tc.after, tc.typed); err == nil {
			t.Errorf("%s is not a match", tc.name)
		}
	}
	for _, tc := range []struct {
		agent, badge, typed string
		want                bool
	}{
		{"pi", "[paste #1 +2 lines]", "line one\nline two", true},
		{"claude", "❯ [Pasted text #2 +1 line]", "line one\nline two", true},
		{"opencode", "┃  [Pasted ~2 lines]", "line one\nline two", true},
		{"custom", "❯ [Pasted text #2 +1 line]", "line one\nline two", true},
		{"claude", "[paste #1 +2 lines]", "line one\nline two", false},
		{"pi", "❯ [Pasted text #2 +1 line]", "line one\nline two", false},
		{"goose", "┃  [Pasted ~2 lines]", "line one\nline two", false},
		{"claude", "❯ [Pasted text #2 +1 line]", "hi", false},
		{"claude", "❯ [Pasted text #2 +1 line]", "one\ntwo\nthree", false},
		{"claude", "> see [Pasted text #2 +1 line] above", "line one\nline two", false},
		{"claude", "❯ draft [Pasted text #2 +1 line]", "line one\nline two", false},
	} {
		err := NewTypedCheck(tc.agent, "❯ ", tc.typed).Shown(tc.badge)
		if (err == nil) != tc.want {
			t.Errorf("badge %q for %q in a %s pane: shown = %v, want %v", tc.badge, tc.typed, tc.agent, err == nil, tc.want)
		}
	}
	if err := VerifyTypedLine("/login anthropic", "/login anthropic"); err != nil {
		t.Errorf("an input line that holds the command and no more: %v", err)
	}
	for _, line := range []string{"/login amazon-bedrock", "x /login anthropic", "/login anthropic x", "/log", ""} {
		if err := VerifyTypedLine(line, "/login anthropic"); err == nil {
			t.Errorf("the input line %q does not hold the command and no more", line)
		}
	}
}

// Rows the agent drew under the typed text after it was typed are a list
// or a dialog over the input, by what they say: a status line whose
// numbers moved is not.
func TestDrawnUnderTheTypedText(t *testing.T) {
	before := "────\n❯ \n────\n π · Model · main · 3.1%/262K"
	check := NewTypedCheck("omp", before, "/mo")
	for after, want := range map[string]bool{
		"────\n❯ /mo\n────\n π · Model · main · 3.1%/262K":                    false,
		"────\n❯ /mo\n────\n π · Model · main · 4.7%/262K":                    false,
		"────\n❯ /mo\n────\n❯ model    Model: a\n  move     Move the session": true,
		"────\n❯ hi\n────\n❯ model    Model: a":                               false, // the text is not there: nothing is under it
	} {
		if got := check.DrawnUnder(after); got != want {
			t.Errorf("DrawnUnder(%q) = %v, want %v", after, got, want)
		}
	}
}

func TestMoreSwaps(t *testing.T) {
	for _, tc := range []struct{ name, before, typed, after string }{
		{"extra line", "> ", "review", "> review\n  then apply"},
		{"history and changed draft", "> ", "review", "> review\nOK\n> something else"},
		{"old non-input prefix", "summary\n> ", "review", "summary\nsummary review\n> something else"},
		{"appended pipe", "> ", "review", "> review |"},
		{"unscrolled short draft", "────\n\n────", "one\ntwo\nthree\nfour\nfive", "────\ntwo\nthree\nfour\nfive\n────"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakePane{screens: []string{tc.before, tc.after}}
			noEnter(t, f, f.reply("claude", tc.typed))
		})
	}
	t.Run("late", func(t *testing.T) {
		f := &fakePane{screens: []string{"> ", "> review"}, captureTakes: settleMax}
		noEnter(t, f, f.reply("claude", "review"))
	})
}

// A modal that came over the screen takes the keys the command would
// take, even where the command's own list under the line would not: the
// command check still refuses Enter on it.
func TestModalOnCommand(t *testing.T) {
	c := NewTypedCheck("omp", "> ", "/model").ForCommand()
	s := "Update available\n[Confirm] [Cancel]\n> /model"
	if err := c.Verify(s); !errors.Is(err, errDialogShown) {
		t.Fatalf("verify = %v, want the dialog named", err)
	}
}
