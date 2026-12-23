package detect

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// permissionText is what the agent's record says of a recorded dialog.
func permissionText(t *testing.T, name, head string) (Choice, string) {
	t.Helper()
	screen, err := os.ReadFile(filepath.Join("testdata/vibe", name+".txt"))
	if err != nil {
		t.Fatal(err)
	}
	command, err := os.ReadFile(filepath.Join("testdata/vibe", name+".cmd"))
	if err != nil {
		t.Fatal(err)
	}
	c, ok := ParseChoice(string(screen))
	if !ok || c.Drawn == nil {
		t.Fatalf("%s: no permission", name)
	}
	return c, "Permission for the file_system.bash tool " + head + "\n" + string(command)
}

// Every recorded dialog that shows its whole command shows it by this
// comparison, however its rows are broken, and no command near it.
func TestAPermissionShowsItsCommandExactly(t *testing.T) {
	for name, head := range map[string]string{
		"real-long-3-rows-120x40":   "(printf *)",
		"real-long-3-rows-47x40":    "(printf *)",
		"real-long-multiwrap-80x40": "(printf *)",
		"real-long-token-47x40":     "(printf *)",
		"real-long-heredoc-47x40":   "(shell syntax requiring approval: redirection)",
	} {
		c, text := permissionText(t, name, head)
		if !c.Shows(text) {
			t.Errorf("%s: %q does not show %q", name, c.Drawn, text)
			continue
		}
		at := strings.Index(text, "\n") + 1
		first, command := text[:at], text[at:]
		for what, other := range map[string]string{
			"another case":       first + strings.ToUpper(command[:1]) + command[1:],
			"a second space":     first + strings.Replace(command, " ", "  ", 1),
			"a space fewer":      first + strings.Replace(command, " ", "", 1),
			"a line for a space": first + strings.Replace(command, " ", "\n", 1),
			"more after it":      text + " x",
			"a line more":        text + "\nx",
			"less":               text[:len(text)-1],
		} {
			// The first word of the long token does end its row.
			if what == "a line for a space" && strings.Contains(name, "token") {
				continue
			}
			if c.Shows(other) {
				t.Errorf("%s: %s is taken for it", name, what)
			}
		}
	}
}

func TestSpacesTheScreenCannotTellAreNotShown(t *testing.T) {
	c := Choice{Width: 10, Drawn: []string{"echo 'aaaa", "bb'", ""}}
	for text, want := range map[string]bool{
		"echo 'aaaa bb'":    true,
		"echo 'aaaabb'":     false, // it would have a row of its own
		"echo 'aaaa  bb'":   false,
		"echo 'aaaa\nbb'":   true,
		"echo 'aaaa bb' ":   false,
		"echo 'aaaa bb'\n":  true,
		"echo 'aaaa\n\nbb'": false,
	} {
		if c.Shows(text) != want {
			t.Errorf("%q: %v", text, !want)
		}
	}
	if wide := (Choice{Width: 20, Drawn: c.Drawn}); wide.Shows("echo 'aaaa bb'") || !wide.Shows("echo 'aaaa\nbb'") {
		t.Error("a break where the next word would have fit is a line of its own")
	}
	long := Choice{Width: 10, Drawn: []string{"cp", "aaaaaaaaaa", "bb c"}}
	if !long.Shows("cp aaaaaaaaaabb c") || long.Shows("cp aaaaaaaaaa bb c") {
		t.Error("a word wider than the box goes on in the next row")
	}
}
