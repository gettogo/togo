package detect

import (
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// recordedWrapped returns each dialog real Claude Code 2.1.347 drew in
// testdata/claude/wrapped with the command it was drawn for.
func recordedWrapped(t *testing.T) map[string][2]string {
	t.Helper()
	files, err := filepath.Glob("testdata/claude/wrapped/*.txt")
	if err != nil || len(files) == 0 {
		t.Fatalf("no recordings: %v", err)
	}
	out := map[string][2]string{}
	for _, f := range files {
		screen, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		cmd, err := os.ReadFile(strings.TrimSuffix(f, ".txt") + ".cmd")
		if err != nil {
			t.Fatal(err)
		}
		out[strings.TrimSuffix(filepath.Base(f), ".txt")] = [2]string{string(screen), string(cmd)}
	}
	return out
}

// The model of the drawing gives every recorded dialog line for line.
func TestClaudeRenderMatchesEveryRecording(t *testing.T) {
	for name, r := range recordedWrapped(t) {
		width, body, ok := claudeFence(r[0])
		if name == "lg" {
			// Sixty lines: the top of the command scrolled away.
			if ok {
				t.Fatalf("%s: a fence on a scrolled dialog", name)
			}
			continue
		}
		if !ok {
			t.Fatalf("%s: no fence", name)
		}
		if got := claudeRender(r[1], width); !slices.Equal(got, body) {
			t.Fatalf("%s at %d:\n got %q\nwant %q", name, width, got, body)
		}
	}
}

// What each recorded dialog allows. A break that a newline could stand
// for as well (a long command that wraps), or a space hidden inside a
// heredoc, keeps it in the terminal.
func TestClaudeCommandOnRecordedDialogs(t *testing.T) {
	not := map[string]bool{"wrap40": true, "g3": true, "s78": true, "y30": true, "y31": true, "y32": true, "y33": true, "hd": true}
	for name, r := range recordedWrapped(t) {
		want := ShownWhole
		switch {
		case name == "lg":
			want = ShownUnread
		case not[name]:
			want = ShownNot
		}
		if got := ClaudeCommand(r[0], r[1]); got != want {
			t.Errorf("%s: %v, want %v", name, got, want)
		}
	}
	// Another command, or one more character, is never taken for it.
	r := recordedWrapped(t)["e1"]
	for _, other := range []string{"touch /usr/local/lib/one /usr/local/share/two", r[1] + "x", "touch /usr/local/lib/one\n/usr/local/share/two /usr/local/include/three"} {
		if got := ClaudeCommand(r[0], other); got == ShownWhole {
			t.Errorf("%q taken for the screen", other)
		}
	}
}

// The words the shell reads: spaces between words do not count, quoted,
// escaped and heredoc text does.
func TestShellSame(t *testing.T) {
	for _, c := range []struct {
		a, b string
		same bool
	}{
		{"rm -rf a b", "rm -rf a  b ", true},
		{"rm -rf / foo", "rm -rf /foo", false},
		{"rm -rf a\nb", "rm -rf a b", false},
		{`echo "a b"`, `echo "a  b"`, false},
		{`echo 'a b'`, `echo 'a  b'`, false},
		{`echo a\ b`, `echo a\  b`, false},
		{"cat <<EOF\na\nEOF", "cat <<EOF\na \nEOF", false},
	} {
		if got := ShellSame(c.a, c.b); got != c.same {
			t.Errorf("%q vs %q: %v", c.a, c.b, got)
		}
	}
}

// For random commands and widths, a screen drawn from another command is
// never taken for the one known.
func TestClaudeCommandNeverTakesAnotherCommand(t *testing.T) {
	rng := rand.New(rand.NewPCG(7, 11))
	words := []string{"rm", "-rf", "/", "foo", "a", "bb", "ccc", "build", "/usr/local/lib/x", `"a b"`, `'c  d'`, `x\ y`, "&&", "|", "<<EOF",
		"averyveryverylongwordthatcannotfitonaline/at/all/whatever/the/width", "", ""}
	command := func() string {
		var b strings.Builder
		for n := 1 + rng.IntN(14); n > 0; n-- {
			b.WriteString(words[rng.IntN(len(words))])
			switch rng.IntN(10) {
			case 0:
				b.WriteString("\n")
			case 1:
				b.WriteString("  ")
			default:
				b.WriteString(" ")
			}
		}
		return strings.TrimRight(b.String(), " ")
	}
	mutate := func(s string) string {
		for n := 1 + rng.IntN(3); n > 0; n-- {
			i := rng.IntN(len(s) + 1)
			switch rng.IntN(6) {
			case 0:
				s = s[:i] + " " + s[i:]
			case 1:
				s = s[:i] + "\n" + s[i:]
			case 2:
				if i < len(s) && (s[i] == ' ' || s[i] == '\n') {
					s = s[:i] + s[i+1:]
				}
			case 3:
				if i < len(s) && s[i] == ' ' {
					s = s[:i] + "\n" + s[i+1:]
				}
			case 4:
				if i < len(s) && s[i] == '\n' {
					s = s[:i] + " " + s[i+1:]
				}
			default:
				s += strings.Repeat(" ", rng.IntN(3))
			}
		}
		return s
	}
	accepted := 0
	for range 20000 {
		known, width := command(), 20+rng.IntN(100)
		drawn := mutate(known)
		if rng.IntN(4) == 0 {
			drawn = command()
		}
		body := claudeRender(drawn, width)
		if len(body) == 0 || len(body) > 20 || !drawable(drawn) {
			continue
		}
		rule := strings.Repeat("╌", width)
		screen := " Bash command\n\n" + rule + "\n" + strings.Join(body, "\n") + "\n" + rule + "\n\n Do you want to proceed?\n ❯ 1. Yes\n   2. No\n"
		if ClaudeCommand(screen, known) != ShownWhole {
			continue
		}
		accepted++
		if !ShellSame(known, drawn) {
			t.Fatalf("width %d: %q taken for a screen drawn from %q", width, known, drawn)
		}
	}
	if accepted < 1000 {
		t.Fatalf("only %d screens accepted: the test proves little", accepted)
	}
}

// A "don't ask again" option that wraps over five lines in a pane of 40
// columns is still read as one option.
func TestALongWrappedOptionInANarrowPane(t *testing.T) {
	for _, name := range []string{"y30", "y31", "y32", "y33"} {
		p, ok := Detect(recordedWrapped(t)[name][0])
		if !ok || len(p.Options) != 4 || !strings.HasPrefix(p.Options[1].Label, "Yes, and don't ask again for touch b * and touch") ||
			p.Options[3].Label != "No" {
			t.Fatalf("%s: %v %+v", name, ok, p.Options)
		}
	}
}
