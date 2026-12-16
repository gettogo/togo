package detect

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Each dialog OMP 19.7 drew against the stand-in: a command drawn whole is
// read exactly, spaces and all; one cut short, or of several lines, is
// not; a file dialog has no command.
func TestOMPCommandOnRecordedDialogs(t *testing.T) {
	for name, want := range map[string]Shown{
		"o1": ShownWhole, "o5": ShownWhole, "o6": ShownWhole,
		"o2": ShownNot, "o3": ShownNot, "o4": ShownNot, "o7": ShownNot,
		"o8": ShownUnread, "o9": ShownUnread,
	} {
		b, err := os.ReadFile(filepath.Join("testdata", "omp", "v19", name+".txt"))
		if err != nil {
			t.Fatal(err)
		}
		got, shown := OMPCommand(string(b))
		if shown != want {
			t.Errorf("%s: %v, want %v", name, shown, want)
		}
		if want == ShownWhole {
			c, _ := os.ReadFile(filepath.Join("testdata", "omp", "v19", name+".cmd"))
			if got != string(c) {
				t.Errorf("%s: read %q, want %q", name, got, c)
			}
		}
		if _, ok := Detect(string(b)); !ok && want != ShownUnread {
			t.Errorf("%s: no prompt detected", name)
		}
	}
}

// A command whose end is inside quotes could hide spaces there.
func TestOMPCommandEndingInQuotes(t *testing.T) {
	b, _ := os.ReadFile(filepath.Join("testdata", "omp", "v19", "o1.txt"))
	screen := strings.Replace(string(b), "Command: touch a.txt ", "Command: echo 'a   ", 1)
	if _, shown := OMPCommand(screen); shown != ShownNot {
		t.Fatalf("%v", shown)
	}
}
