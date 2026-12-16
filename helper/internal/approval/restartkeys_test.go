package approval

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/detect"
	"github.com/gettogo/togo/helper/internal/wire"
)

// ompApproval is omp's recorded dialog and the same dialog with its
// cursor one row down, as Down leaves it.
func ompApproval(t *testing.T) (screen, moved string, p detect.Prompt) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "detect", "testdata", "omp", "v19", "o5.txt"))
	if err != nil {
		t.Fatal(err)
	}
	screen = string(b)
	first, next := "│ ❯ Approve ", "│   Approve bash for this session"
	rows := strings.Split(screen, "\n")
	for i, r := range rows {
		if strings.Contains(r, first) {
			rows[i] = strings.Replace(r, first, "│   Approve ", 1)
		} else if strings.Contains(r, next) {
			rows[i] = strings.Replace(r, next, "│ ❯ "+strings.TrimPrefix(next, "│   "), 1)
		}
	}
	p, ok := detect.Detect(screen)
	if !ok {
		t.Fatal("the recorded dialog is not read")
	}
	return screen, strings.Join(rows, "\n"), p
}

func flat(batches [][]string) []string {
	var out []string
	for _, k := range batches {
		out = append(out, k...)
	}
	return out
}

// The helper dies after each key of one answer in turn (Down, then the
// confirm). The restarted helper finds the request kept, and in doubt:
// neither the workspace nor version 1 types a key for it again.
func TestAHelperThatDiesBetweenTheKeysTypesNoneAfterTheRestart(t *testing.T) {
	screen, moved, p := ompApproval(t)
	for dies := 1; dies <= 2; dies++ {
		for _, road := range []string{"workspace", "version 1"} {
			ctx := context.Background()
			path := filepath.Join(t.TempDir(), "approvals.json")
			tm := &typedTmux{screen: screen}
			calls := 0
			tm.react = func(keys []string) (string, error) {
				if calls++; calls == dies {
					runtime.Goexit() // the helper dies with this key on its way
				}
				if slices.Equal(keys, []string{"Down"}) {
					return moved, nil
				}
				return "", nil
			}
			st := New(Config{Tmux: tm, Pub: &fakePub{}, TTL: 30 * time.Second, Path: path})
			st.PromptSeen(ctx, typedSession, p)
			st.Flush()
			a := st.Pending(typedSession)[0]
			done := make(chan struct{})
			go func() {
				defer close(done)
				st.AnswerTyped(ctx, typed(a.RequestID, 2))
			}()
			<-done
			before := len(flat(tm.keys()))

			tm.show(screen)
			st2 := New(Config{Tmux: tm, Pub: &fakePub{}, TTL: 30 * time.Second, Path: path})
			st2.PromptSeen(ctx, typedSession, p)
			if pend := st2.Pending(typedSession); len(pend) != 1 || pend[0].RequestID != a.RequestID {
				t.Fatalf("dies at key %d, %s: restored %v", dies, road, pend)
			}
			if road == "workspace" {
				if end, why := st2.AnswerTyped(ctx, typed(a.RequestID, 2)); end != TypedNone || why != TypedInDoubt {
					t.Errorf("dies at key %d: %v %q", dies, end, why)
				}
			} else if err := st2.Answer(ctx, a.RequestID, "option:2", wire.ByPhone); err == nil {
				t.Errorf("dies at key %d: version 1 took the answer again", dies)
			}
			if got := flat(tm.keys()); len(got) != before {
				t.Errorf("dies at key %d, %s: keys after the restart %q", dies, road, got[before:])
			}
			st.Flush()
			st2.Flush()
		}
	}
}

// When the doubt cannot be saved before the first key, no key goes; and a
// request kept over an ordinary restart is answered as before, by both.
func TestNoKeyWithoutTheDoubtSavedAndAnAnswerAfterARestart(t *testing.T) {
	screen, moved, p := ompApproval(t)
	react := func(keys []string) (string, error) {
		if slices.Equal(keys, []string{"Down"}) {
			return moved, nil
		}
		return "", nil
	}
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "approvals.json")
	tm := &typedTmux{screen: screen, react: react}
	st := New(Config{Tmux: tm, Pub: &fakePub{}, TTL: 30 * time.Second, Path: path})
	st.PromptSeen(ctx, typedSession, p)
	st.Flush()
	write := st.saver.write
	st.saver.write = func(string, []byte) error { return errors.New("disk full") }
	a := st.Pending(typedSession)[0]
	if end, _ := st.AnswerTyped(ctx, typed(a.RequestID, 2)); end != TypedNone || len(tm.keys()) != 0 {
		t.Fatalf("unsaved: %v, keys %v", end, tm.keys())
	}
	st.Flush()
	st.saver.write = write
	kept, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	for _, road := range []string{"workspace", "version 1"} {
		if err := os.WriteFile(path, kept, 0o600); err != nil {
			t.Fatal(err)
		}
		tm := &typedTmux{screen: screen, react: react}
		st2 := New(Config{Tmux: tm, Pub: &fakePub{}, TTL: 30 * time.Second, Path: path})
		st2.PromptSeen(ctx, typedSession, p)
		if road == "workspace" {
			if end, why := st2.AnswerTyped(ctx, typed(a.RequestID, 2)); end != TypedTaken {
				t.Errorf("after a restart: %v %q", end, why)
			}
		} else if err := st2.Answer(ctx, a.RequestID, "option:2", wire.ByPhone); err != nil {
			t.Errorf("version 1 after a restart: %v", err)
		}
		if got := flat(tm.keys()); !slices.Equal(got, []string{"Down", "Enter"}) {
			t.Errorf("%s: keys %q", road, got)
		}
		st2.Flush()
	}
}
