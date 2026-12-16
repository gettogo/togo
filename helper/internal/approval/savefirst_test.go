package approval

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/detect"
	"github.com/gettogo/togo/helper/internal/panelock"
	"github.com/gettogo/togo/helper/internal/tmux"
)

// heldWriter holds every write until let is closed, and can change the
// screen while the first one waits.
func heldWriter(st *Store, during func()) (let chan struct{}) {
	let = make(chan struct{})
	var once sync.Once
	st.saver.write = func(p string, b []byte) error {
		once.Do(func() {
			if during != nil {
				during()
			}
		})
		<-let
		return writeKept(p, b)
	}
	return let
}

// The pane changes while the doubt is being saved: the keys are chosen
// from a look taken after the save, so none goes to the new screen.
func TestAPaneThatChangesWhileSavingTakesNoKey(t *testing.T) {
	screen, moved, p := ompApproval(t)
	other := recorded(t, "bash-permission.txt")
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "approvals.json")
	tm := &typedTmux{screen: screen, react: func(keys []string) (string, error) {
		if slices.Equal(keys, []string{"Down"}) {
			return moved, nil
		}
		return "", nil
	}}
	st := New(Config{Tmux: tm, Pub: &fakePub{}, TTL: 30 * time.Second, Path: path})
	st.PromptSeen(ctx, typedSession, p)
	st.Flush()
	a := st.Pending(typedSession)[0]
	let := heldWriter(st, func() { tm.show(other) })
	go func() { time.Sleep(100 * time.Millisecond); close(let) }()
	end, why := st.AnswerTyped(ctx, typed(a.RequestID, 2))
	if end == TypedTaken || len(tm.keys()) != 0 {
		t.Fatalf("%v %q, keys %v", end, why, tm.keys())
	}
	st.Flush()
}

// twoPanes routes each session to its own pane.
type twoPanes map[string]*typedTmux

func (m twoPanes) ListSessions(context.Context) ([]tmux.SessionInfo, error) {
	var out []tmux.SessionInfo
	for id := range m {
		out = append(out, tmux.SessionInfo{Name: id, Agent: "claude"})
	}
	return out, nil
}
func (m twoPanes) pane(tgt string) *typedTmux { return m[tgt[1:len(tgt)-1]] }
func (m twoPanes) CapturePane(ctx context.Context, tgt string) (string, error) {
	return m.pane(tgt).CapturePane(ctx, tgt)
}
func (m twoPanes) SendKeys(ctx context.Context, tgt string, lit bool, keys ...string) error {
	return m.pane(tgt).SendKeys(ctx, tgt, lit, keys...)
}
func (m twoPanes) PasteText(ctx context.Context, tgt, text string) error {
	return m.pane(tgt).PasteText(ctx, tgt, text)
}

// Two sessions answer while the writer is held: A's save waits, B's save
// of both comes after it, B's keys are not seen taken and A's are. What
// is on disk at the end keeps B's doubt, and a reopened store types
// nothing for B.
func TestTwoSessionsSavingAtOnceKeepEachDoubt(t *testing.T) {
	screen, moved, p := ompApproval(t)
	const other = "s_bbbbbbbbbb"
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "approvals.json")
	gone := &typedTmux{screen: screen, react: func(keys []string) (string, error) {
		if slices.Equal(keys, []string{"Down"}) {
			return moved, nil
		}
		return "", nil
	}}
	stays := &typedTmux{screen: screen, react: func(keys []string) (string, error) { return moved, nil }}
	panes := twoPanes{typedSession: gone, other: stays}
	st := New(Config{Tmux: panes, Pub: &fakePub{}, TTL: 30 * time.Second, Path: path})
	st.PromptSeen(ctx, typedSession, p)
	st.PromptSeen(ctx, other, p)
	st.Flush()
	a, b := st.Pending(typedSession)[0], st.Pending(other)[0]
	let := heldWriter(st, nil)
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); st.AnswerTyped(ctx, typed(a.RequestID, 2)) }()
	time.Sleep(50 * time.Millisecond)
	go func() { defer wg.Done(); st.AnswerTyped(ctx, typed(b.RequestID, 2)) }()
	time.Sleep(50 * time.Millisecond)
	close(let)
	wg.Wait()
	st.Flush()

	var in persisted
	raw, err := os.ReadFile(path)
	if err != nil || json.Unmarshal(raw, &in) != nil || len(in.Approvals) != 1 || !in.Approvals[0].Doubt {
		t.Fatalf("kept %s (%v)", raw, err)
	}
	stays.show(screen)
	n := len(stays.keys())
	st2 := New(Config{Tmux: panes, Pub: &fakePub{}, TTL: 30 * time.Second, Path: path})
	st2.PromptSeen(ctx, other, p)
	if end, why := st2.AnswerTyped(ctx, typed(b.RequestID, 2)); end != TypedNone || why != TypedInDoubt || len(stays.keys()) != n {
		t.Fatalf("after the restart: %v %q", end, why)
	}
	st2.Flush()
}

// Between keys seen taken and the close of their request, the request
// stays in doubt: a helper that dies there comes back with it in doubt.
func TestKeysSeenTakenKeepTheMarkUntilTheClose(t *testing.T) {
	screen, moved, p := ompApproval(t)
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "approvals.json")
	tm := &typedTmux{screen: screen, react: func(keys []string) (string, error) {
		if slices.Equal(keys, []string{"Down"}) {
			return moved, nil
		}
		return "", nil
	}}
	st := New(Config{Tmux: tm, Pub: &fakePub{}, TTL: 30 * time.Second, Path: path})
	st.PromptSeen(ctx, typedSession, p)
	st.Flush()
	a := st.Pending(typedSession)[0]
	st.mu.Lock()
	e := st.entries[a.RequestID]
	fp := e.fingerprint
	st.mu.Unlock()
	// The pane's lease, as every answer holds it: a stop sent to this
	// session by another test before it does not count.
	held, release, err := panelock.Acquire(ctx, typedSession)
	if err != nil {
		t.Fatal(err)
	}
	end, _, err := st.typeKeys(held, keyed{e: e, session: typedSession, fp: fp,
		shows: func(detect.Prompt, string) bool { return true }, still: func() bool { return true },
		opt: &e.a.Options[1]})
	release()
	if end != TypedTaken {
		t.Fatalf("%v %v", end, err)
	}
	// The helper dies here, before the caller closes the request: what
	// the store would write now is what a restart reads.
	st.Flush()
	st.mu.Lock()
	b, _ := st.keptLocked()
	st.mu.Unlock()
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
	tm.show(screen)
	n := len(tm.keys())
	st2 := New(Config{Tmux: tm, Pub: &fakePub{}, TTL: 30 * time.Second, Path: path})
	st2.PromptSeen(ctx, typedSession, p)
	if end, why := st2.AnswerTyped(ctx, typed(a.RequestID, 2)); end != TypedNone || why != TypedInDoubt || len(tm.keys()) != n {
		t.Fatalf("after the restart: %v %q", end, why)
	}
	st2.Flush()
}
