package approval

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/gettogo/togo/helper/internal/detect"
	"github.com/gettogo/togo/helper/internal/wire"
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

// A file change the hook named goes with the approval of the dialog that
// draws all of it, with the change as drawn; replacing every occurrence
// is not tied.
func TestAnApprovalTakesTheChangeItsDialogDraws(t *testing.T) {
	read := func(name string) string {
		b, err := os.ReadFile(filepath.Join("..", "detect", "testdata", "claude", "edits", name+".txt"))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	for _, c := range []struct {
		name string
		edit wire.FileEdit
		tied bool
	}{
		{"ed1", wire.EditOf("/work/proj/notes.txt", "beta", "BETA", false), true},
		{"ed1", wire.EditOf("/work/proj/notes.txt", "beta", "BETTER", false), false},
		{"ed4", wire.EditOf("/work/proj/notes.txt", "x =", "z =", true), false},
	} {
		screen := read(c.name)
		tm := &typedTmux{screen: screen}
		st := New(Config{Tmux: tm, Pub: &fakePub{}})
		st.EditAsked(typedSession, c.edit)
		p, _ := detect.Detect(screen)
		st.PromptSeen(context.Background(), typedSession, p)
		a := st.Pending(typedSession)[0]
		if tied := a.Change != "" && a.Path == c.edit.Path; tied != c.tied {
			t.Fatalf("%s %+v: change %q", c.name, c.edit, a.Change)
		}
	}
}
