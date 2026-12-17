package session

import (
	"os"
	"strings"
	"testing"
)

// One ordinary reply typed into each supported agent's recorded empty
// input gets its Enter: the placeholder goes, the input's own mark stays,
// nothing else changes. omp and Claude Code drop the hint they draw on an
// empty line ("to change thinking effort") once something is typed, as
// their recorded typed screens show (omp-claude-typed.txt, testdata/typed).
func TestOrdinaryReplyEntersForEveryAgent(t *testing.T) {
	const text = "please run the tests"
	for _, c := range []struct{ agent, file, old, new string }{
		{"opencode", "opencode-idle.ansi", `Ask anything… "Fix a TODO in the codebase"`, text},
		{"omp", "omp-idle.txt", "╰─", ""},
		{"pi", "pi-idle.ansi", "", ""},
		{"claude", "omp-claude-idle.txt", "❯", ""},
		{"codex", "codex-idle.ansi", "Ask Codex to do anything", text},
		{"copilot", "copilot-idle.ansi", "❯", "❯ " + text},
		{"cursor", "cursor-idle.ansi", "Plan, search, build anything", text},
		{"aider", "aider-idle.ansi", ">", "> " + text},
		{"amp", "amp-idle.ansi", "", ""},
		{"cline", "cline-idle.ansi", "❯ What can I do for you?", "❯ " + text},
		{"crush", "crush-idle.ansi", "Ready...", text},
		{"droid", "droid-idle.ansi", `Try "Review the changes in my current branch"`, text},
		{"goose", "goose-idle.ansi", "Enter to send · Ctrl+J newline", text},
		{"kilo", "kilo-idle.ansi", "", ""},
		{"kimi", "kimi-idle.ansi", "│ >", "│ > " + text},
		{"vibe", "vibe-idle.ansi", ">", "> " + text},
	} {
		t.Run(c.agent, func(t *testing.T) {
			b, err := os.ReadFile("../harness/engine/testdata/input/" + c.file)
			if err != nil {
				t.Fatal(err)
			}
			before := verifyCSI.ReplaceAllString(string(b), "")
			lines := strings.Split(before, "\n")
			row := -1
			switch c.agent {
			case "omp", "claude":
				// The hint goes with the first key: the row holds the
				// mark and the reply only.
				for i, l := range lines {
					if strings.HasPrefix(l, c.old+" ") && strings.Contains(l, "to change thinking effort") {
						row = i
					}
				}
				if row < 0 {
					t.Fatal("no input row in the recording")
				}
				lines[row] = c.old + " " + text
			case "pi":
				row = 27
				lines[row] = text
			case "amp":
				row = 36
				r := []rune(lines[row])
				copy(r[2:], []rune(text))
				lines[row] = string(r)
			case "kilo":
				for i, l := range lines {
					if strings.Contains(l, "Code  · ") {
						row = i - 2
					}
				}
				lines[row] = strings.Repeat(" ", 23) + "┃  " + text
			default:
				for i := len(lines) - 1; i >= 0; i-- {
					if strings.Contains(lines[i], c.old) {
						row = i
						break
					}
				}
				if row < 0 {
					t.Fatal("no input row in the recording")
				}
				lines[row] = strings.Replace(lines[row], c.old, c.new, 1)
			}
			t.Logf("now: %q", strings.TrimRight(lines[row], " "))
			if err := NewTypedCheck(c.agent, before, text).Verify(strings.Join(lines, "\n")); err != nil {
				t.Errorf("no Enter: %v", err)
			}
		})
	}
}
