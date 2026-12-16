package approval

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/detect"
	"github.com/gettogo/togo/helper/internal/wire"
)

func recordedFileDialog(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "detect", "testdata", "claude", "edits", name+".txt"))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// Claude Code 2.1.347 asks about every edit of a file with the same
// question and choices. The desk answered one edit and the agent asked
// for another of the same file: a phone answer to the first must not be
// typed into the second.
func TestAPhoneAnswerIsNotTypedIntoAnotherEditOfTheFile(t *testing.T) {
	first, second := recordedFileDialog(t, "ed2"), recordedFileDialog(t, "ed5")
	tm := &typedTmux{screen: first}
	st := New(Config{Tmux: tm, Pub: &fakePub{}})
	p, ok := detect.Detect(first)
	if !ok {
		t.Fatal("no dialog")
	}
	st.PromptSeen(context.Background(), typedSession, p)
	a := st.Pending(typedSession)[0]
	tm.show(second)
	err := st.Answer(context.Background(), a.RequestID, "approve", wire.ByPhone)
	wantKeys(t, tm.keys())
	wantConflict(t, err, wire.ConflictPromptGone, "")
}

// The same edit drawn again is still answered: one key.
func TestAPhoneAnswerStillReachesItsOwnEdit(t *testing.T) {
	screen := recordedFileDialog(t, "ed2")
	tm := &typedTmux{screen: screen}
	st := New(Config{Tmux: tm, Pub: &fakePub{}})
	p, _ := detect.Detect(screen)
	st.PromptSeen(context.Background(), typedSession, p)
	st.PromptSeen(context.Background(), typedSession, p)
	open := st.Pending(typedSession)
	if len(open) != 1 {
		t.Fatalf("%d approvals open", len(open))
	}
	if err := st.Answer(context.Background(), open[0].RequestID, "approve", wire.ByPhone); err != nil {
		t.Fatal(err)
	}
	wantKeys(t, tm.keys(), []string{"1"})
}

// An edit announced after the dialog opened that draws the very same
// change: which one is on screen cannot be told, so nothing is typed, by
// version 1 or by the workspace.
func TestAnotherEditDrawingTheSameChangeStopsTheAnswer(t *testing.T) {
	screen := recordedFileDialog(t, "ed1")
	for _, workspace := range []bool{false, true} {
		tm := &typedTmux{screen: screen}
		now := time.Now()
		st := New(Config{Tmux: tm, Pub: &fakePub{}, Clock: func() time.Time { return now }})
		st.EditAsked(typedSession, wire.EditOf("/work/proj/notes.txt", "beta", "BETA", false))
		p, _ := detect.Detect(screen)
		st.PromptSeen(context.Background(), typedSession, p)
		a := st.Pending(typedSession)[0]
		if a.Change == "" {
			t.Fatal("the dialog was not tied to its edit")
		}
		now = now.Add(2 * time.Second)
		st.EditAsked(typedSession, wire.EditOf("/work/proj/notes.txt", "beta\n", "BETA\n", false))
		if workspace {
			if end, why := st.AnswerTyped(context.Background(), typed(a.RequestID, 1)); end != TypedNone || why != TypedPromptGone {
				t.Fatalf("workspace: %v %q", end, why)
			}
		} else {
			wantConflict(t, st.Answer(context.Background(), a.RequestID, "approve", wire.ByPhone), wire.ConflictPromptGone, "")
		}
		wantKeys(t, tm.keys())
	}
}

// A request kept over a helper update carries the fingerprint from
// before. It is not said to be answered at the desk and gets no key: the
// edit it stood for cannot be told. The dialog opens as a new request,
// which is answered.
func TestARequestKeptOverAnUpdateIsNotTypedIntoAnEdit(t *testing.T) {
	path := keptPath(t)
	screen := recordedFileDialog(t, "ed2")
	tm := &typedTmux{screen: screen}
	pub := &fakePub{}
	st := kept(t, Config{Tmux: tm, Pub: pub, Path: path})
	p, _ := detect.Detect(screen)
	st.PromptSeen(context.Background(), typedSession, p)
	old := st.Pending(typedSession)[0]
	st.Flush()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if p.Fingerprint == detect.OldFingerprint(p) || !strings.Contains(string(b), p.Fingerprint) {
		t.Fatal("the dialog kept its old fingerprint")
	}
	if err := os.WriteFile(path, []byte(strings.ReplaceAll(string(b), p.Fingerprint, detect.OldFingerprint(p))), 0o600); err != nil {
		t.Fatal(err)
	}

	pub = &fakePub{}
	st = kept(t, Config{Tmux: tm, Pub: pub, Path: path})
	eventually(t, "the kept request to close", func() bool { return len(st.Pending(typedSession)) == 0 })
	if got := pub.closed(); len(got) != 1 || got[0] != wire.ResolutionGone {
		t.Fatalf("closed %v", got)
	}
	wantConflict(t, st.Answer(context.Background(), old.RequestID, "approve", wire.ByPhone), wire.ConflictPromptGone, "")
	wantKeys(t, tm.keys())
	st.PromptSeen(context.Background(), typedSession, p)
	now := st.Pending(typedSession)
	if len(now) != 1 || now[0].RequestID == old.RequestID {
		t.Fatalf("open %+v", now)
	}
	if err := st.Answer(context.Background(), now[0].RequestID, "approve", wire.ByPhone); err != nil {
		t.Fatal(err)
	}
	wantKeys(t, tm.keys(), []string{"1"})
}
