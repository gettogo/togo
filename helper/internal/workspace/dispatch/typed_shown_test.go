package dispatch

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gettogo/togo/helper/internal/approval"
	"github.com/gettogo/togo/helper/internal/wire"
)

// Commands and file changes as Claude Code 2.1.347 draws them, from the
// recordings in the detect package.

func wrappedDialog(t *testing.T, name string) (screen, command string) {
	t.Helper()
	dir := filepath.Join("..", "..", "detect", "testdata", "claude", "wrapped")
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

// A command wrapped in a narrow pane, or of several lines, is answered
// when the screen can stand for it alone; the person was shown all of it.
func TestAWrappedCommandIsAnsweredWhole(t *testing.T) {
	for _, name := range []string{"e1", "path40", "multi60"} {
		screen, command := wrappedDialog(t, name)
		r := newTypedRigOn(t, 0, screen, func(a *approval.Store) { a.CommandAsked(answerSession, command) })
		if r.request.Action.Command != command {
			t.Fatalf("%s: the person was shown %q", name, r.request.Action.Command)
		}
		wantState(t, r.answer(t, "k1", "1"), "accepted", "")
		wantTyped(t, r.pane.keys(), "1")
	}
}

// The screen changes to a longer command that starts and wraps alike, or
// the hook named another: nothing is typed.
func TestAWrappedCommandThatChangedGetsNoKey(t *testing.T) {
	screen, command := wrappedDialog(t, "e1")
	r := newTypedRigOn(t, 0, screen, func(a *approval.Store) { a.CommandAsked(answerSession, command) })
	r.svc.beforeCall = func() {
		r.pane.show(strings.Replace(screen, "/usr/local/include/three\n╌", "/usr/local/include/three\n  /etc\n╌", 1))
	}
	r.answer(t, "k1", "1")
	wantState(t, r.receipt(t, "k1"), "withdrawn", approval.TypedPromptGone)
	wantTyped(t, r.pane.keys())
}

// A file edit the agent's hook named is answered when its dialog draws
// all of it; the person was shown the change. A drawing of another change
// to the same file gets no key.
func TestAFileEditIsAnsweredForItsChange(t *testing.T) {
	dir := filepath.Join("..", "..", "detect", "testdata", "claude", "edits")
	b, err := os.ReadFile(filepath.Join(dir, "ed2.txt"))
	if err != nil {
		t.Fatal(err)
	}
	screen := string(b)
	edit := wire.EditOf("/work/proj/notes.txt", "beta\ngamma", "BETA\nGAMMA\nextra", false)
	r := newTypedRigOn(t, 0, screen, func(a *approval.Store) { a.EditAsked(answerSession, edit) })
	if r.request.Action.Kind != "file" || r.request.Action.Target != edit.Path || !strings.Contains(r.request.Question, " 4 +extra") {
		t.Fatalf("the person was shown %+v %q", r.request.Action, r.request.Question)
	}
	wantState(t, r.answer(t, "k1", "1"), "accepted", "")
	wantTyped(t, r.pane.keys(), "1")

	r = newTypedRigOn(t, 0, screen, func(a *approval.Store) { a.EditAsked(answerSession, edit) })
	r.svc.beforeCall = func() { r.pane.show(strings.Replace(screen, " 4 +extra", " 4 +other", 1)) }
	r.answer(t, "k1", "1")
	wantState(t, r.receipt(t, "k1"), "withdrawn", approval.TypedPromptGone)
	wantTyped(t, r.pane.keys())
}

func ompDialog(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "detect", "testdata", "omp", "v19", name+".txt"))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// OMP's shell dialog, its command drawn whole: the chosen option's keys,
// arrows first and Enter once the cursor is on it, and the request shows
// the command with every space.
func TestAnOMPCommandIsAnswered(t *testing.T) {
	screen := ompDialog(t, "o5")
	moved := strings.Replace(strings.Replace(screen, "│ ❯ Approve   ", "│   Approve   ", 1), "│   Approve bash", "│ ❯ Approve bash", 1)
	if moved == screen {
		t.Fatal("the recorded screen changed")
	}
	for choice, keys := range map[string][]string{"1": {"Enter"}, "2": {"Down", "Enter"}} {
		r := newTypedRigAs(t, "omp", 0, screen, func(*approval.Store) {})
		if r.request.Action.Command != "echo  a   b" {
			t.Fatalf("the person was shown %q", r.request.Action.Command)
		}
		r.pane.react = func(k []string) string {
			if k[0] == "Down" {
				return moved
			}
			return ""
		}
		wantState(t, r.answer(t, "k1", choice), "accepted", "")
		wantTyped(t, r.pane.keys(), keys...)
	}
}

// The dialog shows another command between the look and the key, one the
// v1 fingerprint cannot tell apart (only spaces differ): nothing is typed.
func TestAnOMPCommandThatChangedGetsNoKey(t *testing.T) {
	screen := ompDialog(t, "o5")
	r := newTypedRigAs(t, "omp", 0, screen, func(*approval.Store) {})
	r.svc.beforeCall = func() { r.pane.show(strings.Replace(screen, "echo  a   b", "echo a b    ", 1)) }
	r.answer(t, "k1", "1")
	wantState(t, r.receipt(t, "k1"), "withdrawn", approval.TypedPromptGone)
	wantTyped(t, r.pane.keys())
}
