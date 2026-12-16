package engine

import (
	"context"
	"strings"
	"testing"

	"github.com/gettogo/togo/helper/internal/harness/spec"
)

// User message bodies from Pi 0.73.1, Claude Code 2.1.347 (inside
// pasted_content when folded) and OpenCode 2.2.5 on a loopback model.
func TestRecordedPromptText(t *testing.T) {
	long := strings.Repeat("x", 1050)
	for _, tc := range []struct{ draft, pi, claude, openCode string }{
		{"fix the test ", "fix the test", "fix the test", "fix the test "},
		{"fix the test\n", "fix the test", "fix the test", "fix the test\n"},
		{"  alpha  \n   beta  \n", "alpha  \n   beta", "  alpha  \n   beta", "  alpha  \n   beta  \n"},
		{"a\tb", "a    b", "a    b", "a\tb"},
		{"\tindent\t", "indent", "    indent", "\tindent\t"},
		{"x\ty\nsecond\nthird\nfourth  ", "x    y\nsecond\nthird\nfourth", "x    y\nsecond\nthird\nfourth  ", "x\ty\nsecond\nthird\nfourth"},
		{"  " + long + "  ", long, "  " + long + "  ", long},
		{"foo  \r\nbar", "foo  \n\nbar", "foo  \n\nbar", "foo  \n\nbar"},
		{"hello\u00a0", "hello", "hello", "hello\u00a0"},
	} {
		for agent, want := range map[string]string{"pi": tc.pi, "claude": tc.claude, "opencode2": tc.openCode} {
			target := PromptTarget{s: &sess{ad: &adapter{Adapter: &spec.Adapter{Adapter: agent}}}}
			if got := target.RecordedText(tc.draft); got != want {
				t.Errorf("%s got %q, want %q", agent, got, want)
			}
		}
	}
}

func TestSpacesInCapturedRows(t *testing.T) {
	for _, tc := range []struct{ body, text string }{
		{"first\nsecond", "first  \nsecond"},
		{"first\nsecond", "first  second"},
		{"first\n second", "first  second"},
		{"first\n  second", "first  second"},
		{"first\n", "first\n"},
		{"fix the test", "fix the test "},
		{"word\n界 edge", "word界 edge"},
		{"word\n🚀 edge", "word🚀 edge"},
	} {
		if !visiblePaste(tc.body, tc.text) {
			t.Errorf("refused %q for %q", tc.body, tc.text)
		}
	}
	if visiblePaste("one two", "one  two") || visiblePaste("one  two", "one two") || visiblePaste("one\n  two", "one two") {
		t.Fatal("ignored a visible space")
	}
}

func TestTrailingSpaceAtCursor(t *testing.T) {
	for agent, start := range map[string]int{"pi": 0, "claude": 2, "opencode2": 5} {
		s := &sess{e: &Engine{}}
		for _, spaces := range []int{0, 1, 2} {
			s.e.cfg.Cursor = func(context.Context, string) (int, int, bool, error) {
				return start + 4 + spaces, 7, agent == "opencode2", nil
			}
			if _, ok := s.matchRows(t.Context(), agent, "mine", "mine ", 7, start); ok != (spaces == 1) {
				t.Errorf("%s accepted=%v with %d spaces", agent, ok, spaces)
			}
		}
	}
}
