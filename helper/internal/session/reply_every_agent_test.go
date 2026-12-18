package session

import (
	"os"
	"strings"
	"testing"
)

// replyText is the ordinary reply typed into each agent's recorded screen.
const replyText = "please run the tests"

// The recorded idle screen of each of the sixteen supported agents
// (harness/engine/testdata/input), and how its input row reads with the
// reply typed: the placeholder goes, the input's own mark stays.
var agentInputs = []struct{ agent, file, old, new string }{
	{"opencode", "opencode-idle.ansi", `Ask anything… "Fix a TODO in the codebase"`, replyText},
	{"omp", "omp-idle.txt", "╰─", ""},
	{"pi", "pi-idle.ansi", "", ""},
	{"claude", "omp-claude-idle.txt", "❯", ""},
	{"codex", "codex-idle.ansi", "Ask Codex to do anything", replyText},
	{"copilot", "copilot-idle.ansi", "❯", "❯ " + replyText},
	{"cursor", "cursor-idle.ansi", "Plan, search, build anything", replyText},
	{"aider", "aider-idle.ansi", ">", "> " + replyText},
	{"amp", "amp-idle.ansi", "", ""},
	{"cline", "cline-idle.ansi", "❯ What can I do for you?", "❯ " + replyText},
	{"crush", "crush-idle.ansi", "Ready...", replyText},
	{"droid", "droid-idle.ansi", `Try "Review the changes in my current branch"`, replyText},
	{"goose", "goose-idle.ansi", "Enter to send · Ctrl+J newline", replyText},
	{"kilo", "kilo-idle.ansi", "", ""},
	{"kimi", "kimi-idle.ansi", "│ >", "│ > " + replyText},
	{"vibe", "vibe-idle.ansi", ">", "> " + replyText},
}

// agentTyped returns agent c's recorded idle screen, and the same screen
// with the reply typed into its input row.
func agentTyped(t *testing.T, c struct{ agent, file, old, new string }) (before, after string, row int) {
	t.Helper()
	const text = replyText
	b, err := os.ReadFile("../harness/engine/testdata/input/" + c.file)
	if err != nil {
		t.Fatal(err)
	}
	before = verifyCSI.ReplaceAllString(string(b), "")
	lines := strings.Split(before, "\n")
	row = -1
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
	return before, strings.Join(lines, "\n"), row
}

// One ordinary reply typed into each supported agent's recorded empty
// input gets its Enter: the placeholder goes, the input's own mark stays,
// nothing else changes. omp and Claude Code drop the hint they draw on an
// empty line ("to change thinking effort") once something is typed, as
// their recorded typed screens show (omp-claude-typed.txt, testdata/typed).
func TestOrdinaryReplyEntersForEveryAgent(t *testing.T) {
	for _, c := range agentInputs {
		t.Run(c.agent, func(t *testing.T) {
			before, after, _ := agentTyped(t, c)
			if err := NewTypedCheck(c.agent, before, replyText).Verify(after); err != nil {
				t.Errorf("no Enter: %v", err)
			}
		})
	}
}

// The text itself can reappear in a footer or a blank row below the
// editor. Even if every other row around it stayed put, it is not the
// draft that Enter would submit. Include the agents with no prompt mark.
func TestNoReplyOnAnotherRowBelowTheEditor(t *testing.T) {
	for _, a := range agentInputs {
		t.Run(a.agent, func(t *testing.T) {
			before, after, at := agentTyped(t, a)
			lines := strings.Split(after, "\n")
			lines[at] = strings.Replace(lines[at], replyText, "different", 1)
			check := NewTypedCheck(a.agent, before, replyText)
			for i := at + 1; i < len(lines); i++ {
				was := lines[i]
				lines[i] = replyText
				if check.Verify(strings.Join(lines, "\n")) == nil {
					t.Errorf("Enter on row %d for text on row %d", at, i)
				}
				lines[i] = was
			}
		})
	}
}
