package session

import (
	"strings"
	"testing"
)

// openCodeScreen is the OpenCode stand-in's screen at cols columns: its
// banner, then its composer (padding, input, padding, model, and the rule
// it draws to the pane's width), then room. home draws the placeholder of
// an empty input on the home screen.
func openCodeScreen(cols int, home bool, typed string) string {
	input := "┃"
	switch {
	case typed != "":
		input = "┃  " + typed
	case home:
		input = "┃  Ask anything… \"What is this project?\""
	}
	rows := []string{"", "  opencode v2.2.5 (stand-in)", "",
		"  Tip: type a prompt; ECHO, SLOW <n>, PRINT <n>, STORY [n], RUN: <command>, ASK <question> and EXIT script the reply", "",
		"┃", input, "┃", "┃  Build · stand-in standin", "╹" + strings.Repeat("▀", cols-2)}
	for len(rows) < 30 {
		rows = append(rows, "")
	}
	return strings.Join(rows, "\n")
}

// A pane resized after OpenCode drew its idle screen redraws the rule
// under its input to the new width once typing redraws the composer. The
// rule is the same rule, so the typed line is still the live input and
// Enter is pressed: on the home screen with its placeholder and on a
// later one, for a narrower and a wider pane, through the reply's settle.
func TestEnterAfterOpenCodeRedrawsItsRuleToANewWidth(t *testing.T) {
	for _, home := range []bool{true, false} {
		for _, cols := range []int{45, 100} {
			for _, text := range []string{"RUN: ls", "ASK Which color?"} {
				before, after := openCodeScreen(80, home, ""), openCodeScreen(cols, home, text)
				if err := NewTypedCheck("opencode", before, text).Verify(after); err != nil {
					t.Errorf("home %v, %d to %d columns, %q: %v", home, 80, cols, text, err)
				}
				f := &fakePane{screens: []string{before, after}}
				if err := f.reply("opencode", text); err != nil {
					t.Errorf("home %v, %d to %d columns, %q: reply: %v", home, 80, cols, text, err)
				}
			}
		}
	}
}

// The same on OpenCode's recorded idle screen: typing after a resize
// redraws the composer's bottom rule shorter or longer.
func TestEnterAfterRecordedOpenCodeRuleChangesWidth(t *testing.T) {
	before, after, row := agentTyped(t, agentInputs[0])
	lines := strings.Split(after, "\n")
	rule := row + 3
	if !strings.Contains(lines[rule], "╹▀▀▀") {
		t.Fatalf("row %d is not the rule: %q", rule, lines[rule])
	}
	for _, n := range []int{-20, 20} {
		l := append([]string(nil), lines...)
		w := strings.Count(l[rule], "▀") + n
		l[rule] = strings.Repeat(" ", 24) + "╹" + strings.Repeat("▀", w)
		if err := NewTypedCheck("opencode", before, replyText).Verify(strings.Join(l, "\n")); err != nil {
			t.Errorf("rule %+d wide: %v", n, err)
		}
	}
}

// Only the rule's width may change. A rule that gained words, other caps
// or another fill, a row added, removed or changed beside it, or a rule
// standing where the model row stood, is something else drawn under the
// typed text: no Enter.
func TestNoEnterWhenMoreThanTheRuleWidthChanged(t *testing.T) {
	before := openCodeScreen(80, true, "")
	typed := openCodeScreen(100, true, "RUN: ls")
	rule := "╹" + strings.Repeat("▀", 98)
	for name, after := range map[string]string{
		"words on the rule":     strings.Replace(typed, rule, "╹▀▀▀ Update available ▀▀▀", 1),
		"another cap":           strings.Replace(typed, rule, "┗"+strings.Repeat("▀", 98), 1),
		"no cap":                strings.Replace(typed, rule, strings.Repeat("▀", 99), 1),
		"another fill":          strings.Replace(typed, rule, "╹"+strings.Repeat("▄", 98), 1),
		"a mixed fill":          strings.Replace(typed, rule, "╹▀▀▀▀▄▀▀▀▀", 1),
		"a row under the rule":  strings.Replace(typed, rule, rule+"\n[Yes] [No]", 1),
		"a rule under the rule": strings.Replace(typed, rule, rule+"\n"+rule, 1),
		"the model row changed": strings.Replace(typed, "Build · stand-in", "Plan · stand-in", 1),
		"a rule for the model":  strings.Replace(typed, "┃  Build · stand-in standin", "╹▀▀▀▀▀", 1),
		"the rule removed":      strings.Replace(typed, "\n"+rule, "", 1),
	} {
		if after == typed {
			t.Fatalf("%s: the screen did not change", name)
		}
		if err := NewTypedCheck("opencode", before, "RUN: ls").Verify(after); err == nil {
			t.Errorf("Enter with %s", name)
		}
		f := &fakePane{screens: []string{before, after}}
		noEnter(t, f, f.reply("opencode", "RUN: ls"))
	}
}

func TestRuleShape(t *testing.T) {
	for _, tc := range []struct {
		now, was string
		same     bool
	}{
		{"╹▀▀▀▀▀▀", "╹▀▀▀", true},
		{"────────────", "───", true},
		{"╰──────╯", "╰───╯", false},
		{"▀▀", "▀▀▀▀", false},
		{"╹▀▀▀", "▀▀▀▀", false},
		{"╰───╯", "╰───╮", false},
		{"─── ↑ 3 more ───", "───", false},
		{"──────", "━━━━━━", false},
		{"", "", false},
		{"abc", "abc", false},
	} {
		if got := ruleShape(tc.now) != "" && ruleShape(tc.now) == ruleShape(tc.was); got != tc.same {
			t.Errorf("matching frame rules (%q, %q) = %v, want %v", tc.now, tc.was, got, tc.same)
		}
	}
}

// A run of box characters can be part of the draft, another part of
// the screen, or a meter. None is evidence that the editor resized.
func TestRefuseChangedRulesOutsideTheEditorFrame(t *testing.T) {
	before := openCodeScreen(80, true, "")
	after := openCodeScreen(80, true, replyText)
	const bar = "───────────────"
	const model = "┃  Build · stand-in standin"
	for _, tc := range []struct{ name, agent, before, after string }{
		{"meter below frame", "opencode", before + "\n━━━", after + "\n━━━━━━"},
		{"model row", "opencode", strings.Replace(before, model, "┃━━━", 1), strings.Replace(after, model, "┃━━━━━", 1)},
		{"second draft line", "claude", bar + "\n❯\n  ───\n" + bar, bar + "\n❯ " + replyText + "\n  ─────\n" + bar},
		{"only top moved", "claude", bar + "\n❯\n" + bar, "───\n❯ " + replyText + "\n" + bar},
		{"only bottom moved", "claude", bar + "\n❯\n" + bar, bar + "\n❯ " + replyText + "\n───"},
		{"generic progress bar", "custom", ">\n███\n╞━━━╡", "> " + replyText + "\n███\n╞━━━━━━╡"},
		{"two unframed rules", "custom", bar + "\n>\n" + bar, "───\n> " + replyText + "\n───"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakePane{screens: []string{tc.before, tc.after}}
			noEnter(t, f, f.reply(tc.agent, replyText))
		})
	}
}

func TestEnterWhenBothClaudeRulesResizeTogether(t *testing.T) {
	before, after, at := agentTyped(t, agentInputs[3])
	for _, width := range []int{44, 112} {
		rows := strings.Split(after, "\n")
		rows[at-1] = strings.Repeat("─", width)
		rows[at+1] = rows[at-1]
		f := &fakePane{screens: []string{before, strings.Join(rows, "\n")}}
		if err := f.reply("claude", replyText); err != nil {
			t.Errorf("width %d: %v", width, err)
		}
	}
}
