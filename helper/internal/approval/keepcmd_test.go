package approval

import (
	"context"
	"testing"

	"github.com/gettogo/togo/helper/internal/detect"
	"github.com/gettogo/togo/helper/internal/wire"
)

// What a hook named for a request is kept over a restart: the command,
// and a file's change with the edit it was tied to, so the request stays
// answerable without a new hook.
func TestAHookCommandIsKeptOverARestart(t *testing.T) {
	path := keptPath(t)
	screen, command := wrappedRecording(t, "e1")
	tm := &typedTmux{screen: screen}
	st := kept(t, Config{Tmux: tm, Pub: &fakePub{}, Path: path})
	st.CommandAsked(typedSession, command)
	p, _ := detect.Detect(screen)
	st.PromptSeen(context.Background(), typedSession, p)
	a := st.Pending(typedSession)[0]
	if a.Command != command {
		t.Fatalf("not tied: %q", a.Command)
	}
	st.Flush()
	st = kept(t, Config{Tmux: tm, Pub: &fakePub{}, Path: path})
	if got := st.Pending(typedSession); len(got) != 1 || got[0].Command != command {
		t.Fatalf("after the restart %+v", got)
	}
	// The prompt read again with no hook since: the command stays.
	st.PromptSeen(context.Background(), typedSession, p)
	if got := st.Pending(typedSession); len(got) != 1 || got[0].Command != command || got[0].Snippet == "" {
		t.Fatalf("read again %+v", got)
	}
	if end, why := st.AnswerTyped(context.Background(), typed(a.RequestID, 1)); end != TypedTaken {
		t.Fatalf("%v %q", end, why)
	}

	path = keptPath(t)
	screen = recordedFileDialog(t, "ed1")
	edit := wire.EditOf("/work/proj/notes.txt", "beta", "BETA", false)
	st = kept(t, Config{Tmux: &typedTmux{screen: screen}, Pub: &fakePub{}, Path: path})
	st.EditAsked(typedSession, edit)
	p, _ = detect.Detect(screen)
	st.PromptSeen(context.Background(), typedSession, p)
	before := st.Pending(typedSession)[0]
	st.Flush()
	st = kept(t, Config{Tmux: &typedTmux{screen: screen}, Pub: &fakePub{}, Path: path})
	got := st.Pending(typedSession)
	if len(got) != 1 || got[0].Change != before.Change || got[0].Path != before.Path || before.Change == "" {
		t.Fatalf("after the restart %+v", got)
	}
	st.mu.Lock()
	e := st.entries[before.RequestID]
	st.mu.Unlock()
	if e.edit == nil || *e.edit != edit {
		t.Fatalf("edit %+v", e.edit)
	}
}
