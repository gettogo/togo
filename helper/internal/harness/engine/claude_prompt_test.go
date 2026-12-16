package engine

import (
	"os"
	"strings"
	"testing"
)

func TestClaudeEditor(t *testing.T) {
	for _, tc := range []struct {
		file, body string
		visible    bool
	}{
		{"testdata/input/claude-suggested-prompt.ansi", "", true},
		{"testdata/input/claude-typed-over-suggestion.ansi", "x", true},
		{"../adapters/claude/testdata/screens/ask-step1.ansi", "", false},
		{"../../detect/testdata/claude/real-trust-folder.txt", "", false},
		{"../../detect/testdata/claude/plan-approval.txt", "", false},
		{"../../detect/testdata/claude/bash-permission.txt", "", false},
	} {
		data, err := os.ReadFile(tc.file)
		if err != nil {
			t.Fatal(err)
		}
		if got, ok := claudeEditor(string(data)); ok != tc.visible || got != tc.body {
			t.Errorf("%s: visible %t body %q", tc.file, ok, got)
		}
	}
	const rule = "────────────────────\n"
	for _, body := range []string{"", "Try again", "try the edit again", "a ", "a ❯\u00a0b", "one\n  two", "[Pasted text #1]"} {
		got, ok := claudeEditor(rule + "❯ " + body + "\x1b[7m \x1b[0m\n" + rule)
		if !ok || got != strings.ReplaceAll(body, "\n  ", "\n") {
			t.Errorf("%q: %q %t", body, got, ok)
		}
	}
}

func TestClaudeDraftMatches(t *testing.T) {
	const text = "one two\nthree"
	for _, tc := range []struct {
		body string
		ok   bool
	}{
		{text, true}, {"one \ntwo\nthr\nee", true}, {"one twothree", false}, {"one two\nthree ", false}, {"", false}, {"[Pasted text #1]", false}, {"[Pasted text #1]edited", false},
	} {
		if _, ok := pasteMatches("claude", tc.body, text); ok != tc.ok {
			t.Errorf("unexpected match for %q", tc.body)
		}
	}
}
