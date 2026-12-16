package detect

import (
	"os"
	"strings"
	"testing"
)

func readScreen(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// The recorded Claude Code 2.1.319 dialog shows its command whole.
func TestWholeSubjectOfARecordedClaudeDialog(t *testing.T) {
	s, ok := WholeSubject(readScreen(t, "testdata/claude/real-bash-wrapped-path.txt"))
	if !ok || s.Kind != "command" || s.Text != "touch a.txt" {
		t.Fatalf("subject %+v %v", s, ok)
	}
}

// A command of two lines has the same fingerprint as its first line alone:
// it is not shown whole, so it is not taken for that line.
func TestACommandOfSeveralLinesIsNotWhole(t *testing.T) {
	one := readScreen(t, "testdata/claude/real-bash-wrapped-path.txt")
	two := strings.Replace(one, "\n touch a.txt\n", "\n touch a.txt\n rm -rf ~/work\n", 1)
	if two == one {
		t.Fatal("the recorded screen changed")
	}
	p1, _ := Detect(one)
	p2, ok := Detect(two)
	if !ok || p1.Fingerprint != p2.Fingerprint {
		t.Fatalf("expected the fingerprint to miss the second line: %v %q %q", ok, p1.Fingerprint, p2.Fingerprint)
	}
	if s, ok := WholeSubject(two); ok {
		t.Fatalf("two lines taken as whole: %+v", s)
	}
}

// Without the dashed rules, or with a third one, the command's lines
// cannot be told, and nothing counts as whole.
func TestWholeSubjectNeedsExactlyOneFence(t *testing.T) {
	for _, path := range []string{"testdata/claude/bash-permission.txt", "testdata/claude/edit-permission.txt",
		"testdata/claude/plan-approval.txt", "testdata/claude/real-trust-folder.txt"} {
		if s, ok := WholeSubject(readScreen(t, path)); ok {
			t.Fatalf("%s: %+v", path, s)
		}
	}
	screen := readScreen(t, "testdata/claude/real-bash-wrapped-path.txt")
	extra := strings.Replace(screen, "⏺ Bash(touch a.txt)", "⏺ Bash(touch a.txt)\n╌╌╌╌╌╌╌╌", 1)
	if s, ok := WholeSubject(extra); ok {
		t.Fatalf("three rules: %+v", s)
	}
}
