package detect

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func ompScreen(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "omp", name+".txt"))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// Recorded on OMP 18.16.0 (lists), 19.0.1 (forms of several fields) and
// 19.8.4 (forms of one question): only a dialog of the one question, with
// those choices in that order, is that question's.
func TestOMPAsksOnlyOnRecordedDialogs(t *testing.T) {
	color, colors := "Which color should the button be?", []string{"Red", "Green", "Blue"}
	remove := "Delete the build folder?"
	next, work := "What should I work on next?", []string{"Bug fixes", "New feature", "Refactoring"}
	for _, c := range []struct {
		screen, prompt string
		labels         []string
		want           bool
	}{
		{"v19/ask-open", color, colors, true},
		{"v19/ask-moved", color, colors, true},
		{"v19/ask-picked", color, colors, true},
		{"v19/ask-submit", color, colors, true},
		{"v19/ask-yes-no", remove, []string{"Yes", "No"}, true},
		{"real-ask-single", next, work, true},
		{"real-ask-single-moved", next, work, true},

		{"v19/ask-gone", color, colors, false},
		{"v19/ask-open", remove, colors, false},
		{"v19/ask-submit", remove, colors, false},
		{"v19/ask-open", color, []string{"Red", "Blue", "Green"}, false},
		{"v19/ask-open", color, []string{"Red", "Green"}, false},
		{"v19/ask-open", color, append([]string{"Pink"}, colors...), false},
		{"real-ask-single", next, []string{"Bug fixes", "New feature"}, false},
		// A paragraph the record does not hold, another field, a batch, a
		// list of boxes and a shell approval.
		{"v19/ask-intro", remove, []string{"Yes, delete it", "No, keep it"}, false},
		{"v19/ask-intro-submit", remove, []string{"Yes, delete it", "No, keep it"}, false},
		{"real-form-open", color, colors, false},
		{"real-form-submit", color, colors, false},
		{"real-ask-tabs-second", "How should the feature ship?", []string{"Feature flag", "Direct release"}, false},
		{"real-ask-multi", "Which areas should the new feature touch?", []string{"Backend", "Frontend", "Database"}, false},
		{"v19/bash-cwd", "Allow tool: bash", []string{"Approve", "Approve bash for this session", "Deny"}, false},
	} {
		if got := OMPAsksOnly(ompScreen(t, c.screen), c.prompt, c.labels); got != c.want {
			t.Errorf("%s asking %q %q: %v", c.screen, c.prompt, c.labels, got)
		}
	}
}

// A question of two lines ends in the one the person saw: ParseChoice
// reads the last line alone.
func TestOMPAsksOnlyReadsTheWholeQuestion(t *testing.T) {
	screen := ompScreen(t, "real-ask-single")
	line := "│ What should I work on next?"
	at := strings.LastIndex(screen, line)
	longer := screen[:at] + strings.Replace(screen[at:], line, "│ Everything will be deleted. "+strings.Repeat(" ", 70)+"│\n"+line, 1)
	if OMPAsksOnly(longer, "What should I work on next?", []string{"Bug fixes", "New feature", "Refactoring"}) {
		t.Fatal("took the last line for the question")
	}
}

// The approval says nothing of the folder the call named (/usr/local).
func TestOMPShellDialogHidesItsFolder(t *testing.T) {
	screen := ompScreen(t, "v19/bash-cwd")
	if command, shown := OMPCommand(screen); shown != ShownWhole || command != "touch b.txt" {
		t.Fatalf("read %q %v", command, shown)
	}
	if strings.Contains(screen[strings.LastIndex(screen, "╭─── x"):], "/usr/local") {
		t.Fatal("the dialog names the folder; the command could be answered")
	}
}
