package dispatch

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gettogo/togo/helper/internal/approval"
	"github.com/gettogo/togo/helper/internal/detect"
	"github.com/gettogo/togo/helper/internal/wire"
	"github.com/gettogo/togo/helper/internal/workspace/store"
	"github.com/gettogo/togo/helper/internal/workspace/terminal"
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

// OMP's shell dialog, even with its command drawn whole, does not say
// where the command runs: it is left to the terminal and gets no key.
func TestAnOMPCommandIsLeftToTheTerminal(t *testing.T) {
	r := newAnswerRig(t, "live")
	pane := &paneTmux{screen: ompDialog(t, "o5"), agent: "omp"}
	apr := approval.New(approval.Config{Tmux: pane, Pub: quietPub{}})
	p, _ := detect.Detect(pane.screen)
	apr.PromptSeen(t.Context(), answerSession, p)
	open := apr.Pending(answerSession)
	if len(open) != 1 || open[0].Command != "echo  a   b" {
		t.Fatalf("approvals %+v", open)
	}
	a := open[0]
	why, lasting := terminal.TypedOffer(a)
	if why == "" || !lasting {
		t.Fatalf("offered: %q %v", why, lasting)
	}
	if err := r.db.RecordReading(t.Context(), store.Reading{ConversationID: "chat", Requests: []store.RequestUpdate{askedOf(a, "u1")}}); err != nil {
		t.Fatal(err)
	}
	r.roster.set(Binding{terminal.Binding{Incarnation: answerProcess, ConversationID: "chat", Generation: "g", SessionID: answerSession, Agent: "omp",
		Availability: "online", OpenRequests: []string{a.RequestID}}})
	r.svc.SetAnswers(apr, r.agent)
	r.request = r.find(t, a.RequestID)
	wantState(t, r.answer(t, "k1", "1"), "refused", why)
	wantTyped(t, pane.keys())
}
