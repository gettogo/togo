package approval

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/gettogo/togo/helper/internal/detect"
)

func wrappedRecording(t *testing.T, name string) (screen, command string) {
	t.Helper()
	dir := filepath.Join("..", "detect", "testdata", "claude", "wrapped")
	b, err := os.ReadFile(filepath.Join(dir, name+".txt"))
	if err != nil {
		t.Fatal(err)
	}
	c, err := os.ReadFile(filepath.Join(dir, name+".cmd"))
	if err != nil {
		t.Fatal(err)
	}
	return string(b), string(c)
}

// The command the hook named before the dialog was drawn, or after it,
// goes with the approval when the dialog shows it whole; another command,
// or two that fit, leave it without one.
func TestAnApprovalTakesTheCommandItsDialogShows(t *testing.T) {
	screen, command := wrappedRecording(t, "e1")
	open := func(before ...string) (*Store, *typedTmux) {
		tm := &typedTmux{screen: screen}
		st := New(Config{Tmux: tm, Pub: &fakePub{}})
		for _, c := range before {
			st.CommandAsked(typedSession, c)
		}
		p, ok := detect.Detect(screen)
		if !ok {
			t.Fatal("no dialog")
		}
		st.PromptSeen(context.Background(), typedSession, p)
		return st, tm
	}
	only := func(st *Store) string {
		t.Helper()
		open := st.Pending(typedSession)
		if len(open) != 1 {
			t.Fatalf("%d approvals open", len(open))
		}
		return open[0].Command
	}
	if st, _ := open("ls", command); only(st) != command {
		t.Fatalf("before the dialog: %q", only(st))
	}
	st, _ := open()
	if only(st) != "" {
		t.Fatal("a command with no hook")
	}
	st.CommandAsked(typedSession, command)
	if only(st) != command {
		t.Fatalf("after the dialog: %q", only(st))
	}
	if st, _ := open("touch /usr/local/lib/one /usr/local/share/two"); only(st) != "" {
		t.Fatalf("another command: %q", only(st))
	}
	if st, _ := open(command, command+" "); only(st) != "" {
		t.Fatalf("two that fit: %q", only(st))
	}
}
