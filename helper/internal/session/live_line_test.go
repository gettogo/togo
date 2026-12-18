package session

import (
	"strings"
	"testing"
)

// Only the last prompt row on the screen is the live input: the typed
// text on a prompt row with another prompt row under it stands in an
// echo, and Enter would send what the lower row holds. Built on Claude
// Code's recorded framed prompt, whose mark a no-break space follows.
func TestEnterOnlyOnLastPromptRow(t *testing.T) {
	before, _ := typedScreens(t, "claude-long")
	replace := func(body string) string { return strings.Replace(before, "❯\u00a0Try \"fix lint errors\"", body, 1) }
	if before == replace("") {
		t.Fatal("fixture changed")
	}
	t.Run("live", func(t *testing.T) {
		f := &fakePane{screens: []string{before, replace("❯ review")}}
		if err := f.reply("claude", "review"); err != nil {
			t.Fatal(err)
		}
	})
	for _, tc := range []struct{ name, before, after string }{
		{"echoAboveTheFrame", before, "❯ review\n" + replace("❯ different")},
		{"emptyLineUnder", "> ", "> review\n> "},
		{"echoAboveTheIdleFrame", before, "❯ review\n" + before},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakePane{screens: []string{tc.before, tc.after}}
			noEnter(t, f, f.reply("claude", "review"))
		})
	}
}

// The line holds the typed text and nothing else. A row under it in the
// editor, whose text or words the screen showed elsewhere before (an
// earlier turn), is still a row of the draft; a placeholder's first word
// before the text is text in the line, not the prompt's mark.
func TestEnterOnlyOnTheTypedDraft(t *testing.T) {
	before, _ := typedScreens(t, "claude-long")
	replace := func(body string) string { return strings.Replace(before, "❯\u00a0Try \"fix lint errors\"", body, 1) }
	for _, tc := range []struct{ name, before, after string }{
		{"continuationShownBefore", "apply fix\n" + before, "apply fix\n" + replace("❯ review\n  apply fix")},
		{"continuationOfKnownWords", "fix the tests then apply changes\n" + before, "fix the tests then apply changes\n" + replace("❯ review\n  then apply")},
		{"placeholderWordBefore", before, replace("❯ Try review")},
		{"footerWordsUnder", "> Enter to send\nEsc to cancel   Tab to edit", "> review\n  cancel edit\nEsc to cancel   Tab to edit"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakePane{screens: []string{tc.before, tc.after}}
			noEnter(t, f, f.reply("claude", "review"))
		})
	}
}
