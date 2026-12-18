package engine

import (
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/gettogo/togo/helper/internal/session"
)

// adapterList returns the command-list shape the named built-in adapter
// declares, nil when it declares none.
func adapterList(t *testing.T, name string) *regexp.Regexp {
	t.Helper()
	b, err := os.ReadFile("../adapters/" + name + "/" + name + ".yaml")
	if err != nil {
		t.Fatal(err)
	}
	a, err := compileAdapter(b, "test")
	if err != nil {
		t.Fatal(err)
	}
	if a.Input == nil || a.Input.List == "" {
		return nil
	}
	return regexp.MustCompile(a.Input.List)
}

// A command check lets a prompt-marked row stand under the line only in
// the shape the agent's own completion list was recorded in. A sentence
// that names the command, wherever the name stands, a row with another
// prompt mark, or a list on an agent with none recorded is another input
// line: no Enter.
func TestCommandListOnlyInItsRecordedShape(t *testing.T) {
	omp := adapterList(t, "omp")
	if omp == nil {
		t.Fatal("omp declares no command list")
	}
	const typed = "/login anthropic"
	for _, tc := range []struct{ name, before, screen string }{
		{"sentenceUnderGeneric", "> Enter to send", "> /login anthropic\nLogin requested\n> describe login failure"},
		{"nameFirst", "╰─", "╰─ /login anthropic\n❯ login failed again"},
		{"nameMiddle", "╰─", "╰─ /login anthropic\n❯ please login now"},
		{"nameLast", "╰─", "╰─ /login anthropic\n❯ it failed at login"},
		{"nameAfterSign", "╰─", "╰─ /login anthropic\n❯ ⤵ login failed again"},
		{"nameAsCommand", "╰─", "╰─ /login anthropic\n❯ /login is what I ran"},
		{"nameWithGap", "╰─", "╰─ /login anthropic\n❯ so  login  failed"},
		{"otherMarkWords", "╰─", "╰─ /login anthropic\n› run the tests"},
		{"listMarkWords", "╰─", "╰─ /login anthropic\n❯ run the tests"},
		{"otherCommand", "╰─", "╰─ /login anthropic\n❯ ⤵  logout          Logout from OAuth provider     █"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := session.NewTypedCheck("omp", tc.before, typed).ListedBy(omp)
			if at, err := c.Where(tc.screen); err == nil {
				t.Errorf("Enter allowed on row %d", at)
			}
		})
	}
	for _, tc := range []struct{ name, typed, before, screen string }{
		{"ompList", "/log", "omp-idle", "omp-popup"},
		{"ompClaudeThemeList", "/mo", "omp-claude-idle", "omp-claude-menu"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before, screen := screenFile(t, tc.before), screenFile(t, tc.screen)
			if _, err := session.NewTypedCheck("omp", before, tc.typed).ListedBy(omp).Where(screen); err != nil {
				t.Errorf("recorded list refused: %v", err)
			}
			if _, err := session.NewTypedCheck("claude", before, tc.typed).ListedBy(adapterList(t, "claude")).Where(screen); err == nil {
				t.Error("an agent without a recorded list took it as one")
			}
			if _, err := session.NewTypedCheck("omp", before, "/zz").ListedBy(omp).Where(strings.Replace(screen, " "+tc.typed, " /zz", 1)); err == nil {
				t.Error("a list that offers other commands was taken for the typed one's")
			}
		})
	}
}
