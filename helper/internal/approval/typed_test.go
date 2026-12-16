package approval

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/detect"
	"github.com/gettogo/togo/helper/internal/tmux"
	"github.com/gettogo/togo/helper/internal/tmux/tmuxtest"
	"github.com/gettogo/togo/helper/internal/wire"
)

const typedSession = "s_aaaaaaaaaa"

// typedTmux shows a screen and records every key; react says what the
// screen shows after keys, and may fail the send. Without it the dialog
// leaves the screen.
type typedTmux struct {
	mu     sync.Mutex
	screen string
	sent   [][]string
	react  func(keys []string) (string, error)
}

func (f *typedTmux) ListSessions(context.Context) ([]tmux.SessionInfo, error) {
	return []tmux.SessionInfo{{Name: typedSession, Bib: "03", Agent: "claude"}}, nil
}

func (f *typedTmux) CapturePane(context.Context, string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.screen, nil
}

func (f *typedTmux) SendKeys(_ context.Context, _ string, _ bool, keys ...string) error {
	f.mu.Lock()
	f.sent = append(f.sent, keys)
	react := f.react
	f.mu.Unlock()
	next, err := "", error(nil)
	if react != nil {
		next, err = react(keys)
	}
	f.mu.Lock()
	f.screen = next
	f.mu.Unlock()
	return err
}

func (f *typedTmux) PasteText(context.Context, string, string) error {
	return errors.New("no paste here")
}

func (f *typedTmux) show(screen string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.screen = screen
}

func (f *typedTmux) keys() [][]string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.sent)
}

func recorded(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "detect", "testdata", "claude", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// typedOn opens the approval for screen and returns it.
func typedOn(t *testing.T, tm *typedTmux, clock func() time.Time) (*Store, wire.Approval) {
	t.Helper()
	p, ok := detect.Detect(tm.screen)
	if !ok {
		t.Fatal("no prompt on the screen")
	}
	st := New(Config{Tmux: tm, Pub: &fakePub{}, Clock: clock})
	st.PromptSeen(context.Background(), typedSession, p)
	open := st.Pending(typedSession)
	if len(open) != 1 {
		t.Fatalf("%d approvals open", len(open))
	}
	return st, open[0]
}

func anyAsked(wire.Approval) bool         { return true }
func anyShown(detect.Prompt, string) bool { return true }
func typed(id string, n int) Typed {
	return Typed{RequestID: id, N: n, Asks: anyAsked, Shows: anyShown}
}
func wantKeys(t *testing.T, got [][]string, want ...[]string) {
	t.Helper()
	if !slices.EqualFunc(got, want, slices.Equal[[]string]) {
		t.Fatalf("keys %q, want %q", got, want)
	}
}

// Only the chosen option's key is typed, "always" only when it is the one
// chosen, and the request keeps no choice: the screen proves none.
func TestTypedAnswerTypesOnlyTheChosenOption(t *testing.T) {
	for _, n := range []int{1, 2} {
		tm := &typedTmux{screen: recorded(t, "real-bash-wrapped-path.txt")}
		st, a := typedOn(t, tm, nil)
		end, why := st.AnswerTyped(context.Background(), typed(a.RequestID, n))
		if end != TypedTaken || why != "" {
			t.Fatalf("option %d: %v %q", n, end, why)
		}
		wantKeys(t, tm.keys(), []string{[]string{"1", "2"}[n-1]})
		e, ok := st.Ended(a.RequestID)
		if !ok || e.Resolution != wire.ResolutionPhone || e.Decision != "" || e.Choice != "" {
			t.Fatalf("ended %+v %v", e, ok)
		}
	}
}

// Nothing is typed while the request is not what the person saw, is past
// its expiry, was answered elsewhere, or the screen does not show it.
func TestTypedAnswerTypesNothingUnlessItIsTheSameRequest(t *testing.T) {
	now := time.Now()
	clock := func() time.Time { return now }
	cases := []struct {
		name string
		edit func(st *Store, a wire.Approval, t *Typed)
		why  string
	}{
		{"changed", func(_ *Store, _ wire.Approval, t *Typed) { t.Asks = func(wire.Approval) bool { return false } }, TypedChanged},
		{"not shown", func(_ *Store, _ wire.Approval, t *Typed) { t.Shows = func(detect.Prompt, string) bool { return false } }, TypedPromptGone},
		{"no such option", func(_ *Store, _ wire.Approval, t *Typed) { t.N = 9 }, TypedChanged},
		{"desk", func(st *Store, _ wire.Approval, _ *Typed) { st.PromptGone(context.Background(), typedSession) }, TypedElsewhere},
		{"due", func(*Store, wire.Approval, *Typed) { now = now.Add(DefaultTTL + time.Second) }, TypedExpired},
	}
	for _, c := range cases {
		now = time.Now()
		tm := &typedTmux{screen: recorded(t, "real-bash-wrapped-path.txt")}
		st, a := typedOn(t, tm, clock)
		in := typed(a.RequestID, 1)
		c.edit(st, a, &in)
		if end, why := st.AnswerTyped(context.Background(), in); end != TypedNone || why != c.why {
			t.Fatalf("%s: %v %q, want %q", c.name, end, why, c.why)
		}
		wantKeys(t, tm.keys())
		if c.name == "due" {
			// Not renewed here: a renewal is a request the person has not
			// seen.
			if w, ok := st.Waiting(a.RequestID); !ok || !w.ExpiresAt.Equal(*a.ExpiresAt) {
				t.Fatalf("renewed: %+v", w)
			}
		}
	}
	// Another dialog on the screen now, with the same choices.
	tm := &typedTmux{screen: recorded(t, "real-bash-wrapped-path.txt")}
	st, a := typedOn(t, tm, nil)
	tm.screen = strings.ReplaceAll(tm.screen, "touch a.txt", "rm -rf build")
	if end, why := st.AnswerTyped(context.Background(), typed(a.RequestID, 1)); end != TypedNone || why != TypedPromptGone {
		t.Fatalf("another dialog: %v %q", end, why)
	}
	wantKeys(t, tm.keys())
}

func trustMoved(t *testing.T) string {
	screen := recorded(t, "real-trust-folder.txt")
	moved := strings.Replace(strings.Replace(screen, " ❯ No, exit", "   No, exit", 1), "   Yes, I trust", " ❯ Yes, I trust", 1)
	if moved == screen {
		t.Fatal("the recorded screen changed")
	}
	return moved
}

// Moves first; the confirm only once the screen shows the cursor on the
// option.
func TestTypedMovesThenConfirm(t *testing.T) {
	moved := trustMoved(t)
	tm := &typedTmux{screen: recorded(t, "real-trust-folder.txt")}
	tm.react = func(keys []string) (string, error) {
		if keys[0] == "Down" {
			return moved, nil
		}
		return "", nil
	}
	st, a := typedOn(t, tm, nil)
	if end, why := st.AnswerTyped(context.Background(), typed(a.RequestID, 2)); end != TypedTaken {
		t.Fatalf("%v %q", end, why)
	}
	wantKeys(t, tm.keys(), []string{"Down"}, []string{"Enter"})
}

// Keys partly typed and then a failure are a doubt, never "not sent": the
// cursor never arrives, a send fails, or the process dies after the moves.
func TestPartlyTypedKeysAreADoubt(t *testing.T) {
	trust := recorded(t, "real-trust-folder.txt")
	tm := &typedTmux{screen: trust}
	tm.react = func([]string) (string, error) { return trust, nil }
	st, a := typedOn(t, tm, nil)
	if end, _ := st.AnswerTyped(context.Background(), typed(a.RequestID, 2)); end != TypedDoubt {
		t.Fatalf("cursor never arrived: %v", end)
	}
	wantKeys(t, tm.keys(), []string{"Down"})
	if _, ok := st.Waiting(a.RequestID); !ok {
		t.Fatal("a doubtful answer closed the request")
	}

	tm = &typedTmux{screen: recorded(t, "real-bash-wrapped-path.txt")}
	tm.react = func([]string) (string, error) { return "", errors.New("tmux went away") }
	st, a = typedOn(t, tm, nil)
	if end, _ := st.AnswerTyped(context.Background(), typed(a.RequestID, 1)); end != TypedDoubt {
		t.Fatalf("failed send: %v", end)
	}

	// The process dies right after the moves: no confirm follows.
	tm = &typedTmux{screen: trust}
	tm.react = func([]string) (string, error) { runtime.Goexit(); return "", nil }
	st, a = typedOn(t, tm, nil)
	done := make(chan struct{})
	go func() {
		defer close(done)
		st.AnswerTyped(context.Background(), typed(a.RequestID, 2))
	}()
	<-done
	wantKeys(t, tm.keys(), []string{"Down"})
	if _, ok := st.Waiting(a.RequestID); !ok {
		t.Fatal("the request closed")
	}
}

// A pane scrolled back at the desk is in copy mode, where tmux reads keys
// as its own: the answer still reaches the agent, once.
func TestTypedAnswerReachesAPaneInCopyMode(t *testing.T) {
	tm := tmuxtest.New(t)
	dir := t.TempDir()
	script, screen, log := filepath.Join(dir, "stub.sh"), filepath.Join(dir, "screen.txt"), filepath.Join(dir, "keys.log")
	stub := `cat "$2"
stty raw -echo
while :; do
	k=$(dd bs=1 count=1 2>/dev/null)
	printf '%s' "$k" >> "$1"
	printf '\033[2J\033[Hanswered\r\n'
done
`
	for path, body := range map[string]string{script: stub, screen: recorded(t, "real-bash-wrapped-path.txt")} {
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := tm.NewSession(context.Background(), tmux.NewSessionOpts{Name: typedSession, Dir: dir, Cols: 120, Rows: 40,
		Command: []string{"/bin/sh", script, log, screen}}); err != nil {
		t.Fatal(err)
	}
	var p detect.Prompt
	eventually(t, "the dialog", func() bool {
		s, err := tm.CapturePane(context.Background(), target(typedSession))
		var ok bool
		p, ok = detect.Detect(s)
		return err == nil && ok
	})
	st := New(Config{Tmux: tm, Pub: &fakePub{}})
	st.PromptSeen(context.Background(), typedSession, p)
	open := st.Pending(typedSession)
	if len(open) != 1 {
		t.Fatalf("%d approvals open", len(open))
	}
	mode := func() string {
		out, err := exec.Command(tm.Bin, append(slices.Clone(tm.Socket), "display-message", "-p", "-t", target(typedSession),
			"#{pane_in_mode}")...).CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		return strings.TrimSpace(string(out))
	}
	if out, err := exec.Command(tm.Bin, append(slices.Clone(tm.Socket), "copy-mode", "-t", target(typedSession))...).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if mode() != "1" {
		t.Fatal("the pane is not in copy mode")
	}
	if end, why := st.AnswerTyped(context.Background(), typed(open[0].RequestID, 1)); end != TypedTaken {
		t.Fatalf("%v %q", end, why)
	}
	eventually(t, "the key", func() bool { b, _ := os.ReadFile(log); return string(b) == "1" })
	time.Sleep(200 * time.Millisecond)
	if b, _ := os.ReadFile(log); string(b) != "1" {
		t.Fatalf("the agent read %q", b)
	}
	if mode() != "0" {
		t.Fatal("the pane stayed in copy mode")
	}
}
