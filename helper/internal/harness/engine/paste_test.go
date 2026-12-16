package engine

import (
	"strings"
	"testing"
)

func TestPasteProof(t *testing.T) {
	ten := strings.Repeat("a\n", 9) + "b"
	eleven := ten + "\nc"
	for _, tc := range []struct {
		agent, body, text string
		ok                bool
	}{
		{"pi", "[paste #1 +11 lines]", eleven, true},
		{"pi", "[paste #1 +10 lines]", ten, false},
		{"pi", "[paste #1 +12 lines]", eleven, false},
		{"pi", "[paste #1 1000 chars]", strings.Repeat("é", 1000), false},
		{"pi", "[paste #1 1002 chars]", strings.Repeat("🙂", 501), true},
		{"pi", "[paste #1 1001 chars]", strings.Repeat("🙂", 501), false},
		{"claude", "[Pasted text #2]", strings.Repeat("x", 800), false},
		{"claude", "[Pasted text #2]", strings.Repeat("x", 801), true},
		{"claude", "[Pasted text #3 +1 line]", strings.Repeat("x", 801) + "\na", true},
		{"claude", "[Pasted text #3 +3 lines]", "a\nb\nc\nd", true},
		{"claude", "[Pasted text #3 +2 lines]", "a\nb\nc", false},
		{"claude", "[Pasted text #3 +4 lines]", "a\nb\nc\nd", false},
		{"opencode2", "[Pasted ~1 lines]", strings.Repeat("x", 150), false},
		{"opencode2", "[Pasted ~1 lines]", strings.Repeat("x", 151), true},
		{"opencode2", "[Pasted ~3 lines]", "a\nb\nc\n", true},
		{"opencode2", "[Pasted ~2 lines]", "a\nb", false},
		{"opencode2", "[Pasted ~4 lines]", "a\nb\nc", false},
	} {
		p, ok := pasteMatches(tc.agent, tc.body, tc.text)
		if ok != tc.ok || ok && (p.badge != tc.body || p.separator != (tc.agent == "opencode2")) {
			t.Errorf("%s %q with %d units: %v %v", tc.agent, tc.body, pasteLength(tc.text), p, ok)
		}
		for _, bad := range []string{"mine", tc.body + " extra", "x" + tc.body} {
			if _, ok := pasteMatches(tc.agent, bad, tc.text); ok {
				t.Errorf("accepted %q", bad)
			}
		}
	}
}

func TestLiteralBadgeDoesNotProveAShortPaste(t *testing.T) {
	for agent, badge := range map[string]string{
		"pi":        "[paste #1 1050 chars]",
		"claude":    "[Pasted text #1]",
		"opencode2": "[Pasted ~1 lines]",
	} {
		if _, ok := pasteMatches(agent, badge, badge); ok {
			t.Errorf("%s accepted a badge as the literal input", agent)
		}
	}
}

func TestPasteProofReadsVisibleText(t *testing.T) {
	for _, tc := range []struct {
		body, text string
		ok         bool
	}{
		{"café\ntwo", "café two", true},
		{"café\ntwo", "café\ntwo", true},
		{"café two", "café\ntwo", false},
		{"café\ntwo", "café  two", false},
		{"café\ntwo", "café three", false},
		{"first\n\nlast", "first\n\nlast", true},
		{"draft", "draft ", false},
		{"same first\nother", "same first\nsecond", false},
	} {
		if visiblePaste(tc.body, tc.text) != tc.ok {
			t.Errorf("%q vs %q", tc.body, tc.text)
		}
	}
}
