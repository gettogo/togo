package session

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/panelock"
)

// fakePane records calls in order and serves screens from a script, one
// per capture; past the end it repeats the last. The first capture is the
// one ahead of the paste. With capErr, captures fail from the one numbered
// failFrom on (all of them when it is zero).
type fakePane struct {
	screens  []string
	calls    []string
	now      *time.Duration
	capErr   error
	failFrom int
}

func (f *fakePane) PasteText(_ context.Context, _, _ string) error {
	f.calls = append(f.calls, "paste")
	return nil
}

func (f *fakePane) SendKeys(_ context.Context, _ string, _ bool, keys ...string) error {
	f.calls = append(f.calls, "keys "+keys[0]+" at "+f.now.String())
	return nil
}

func (f *fakePane) CaptureHistory(context.Context, string, int, bool) (string, error) {
	f.calls = append(f.calls, "capture")
	n := countOf(f.calls, "capture")
	if f.capErr != nil && n >= f.failFrom {
		return "", f.capErr
	}
	return f.screens[min(len(f.screens), n)-1], nil
}

func countOf(calls []string, s string) int {
	n := 0
	for _, c := range calls {
		if c == s {
			n++
		}
	}
	return n
}

func fakeSleep(now *time.Duration) func(context.Context, time.Duration) error {
	return func(_ context.Context, d time.Duration) error { *now += d; return nil }
}

func lastCall(f *fakePane) string { return f.calls[len(f.calls)-1] }

func TestSettleFast(t *testing.T) {
	var now time.Duration
	f := &fakePane{screens: []string{"> ", "> hi", "> hi"}, now: &now}
	if err := typeReply(context.Background(), f, "s_abcdefghij", "hi", true, fakeSleep(&now)); err != nil {
		t.Fatal(err)
	}
	// The reply shows from the first interval, so Enter waits only for
	// the minimum, rounded up to whole intervals.
	if got, want := lastCall(f), "keys Enter at 150ms"; got != want {
		t.Fatalf("last call %q, want %q", got, want)
	}
}

func TestSettleNeverSettles(t *testing.T) {
	var now time.Duration
	screens := make([]string, 30)
	for i := range screens {
		screens[i] = "spinner " + string(rune('a'+i))
	}
	f := &fakePane{screens: screens, now: &now}
	if err := typeReply(context.Background(), f, "s_abcdefghij", "hi", true, fakeSleep(&now)); err == nil {
		t.Fatal("a screen that never shows the reply must not press Enter")
	}
	for _, c := range f.calls {
		if strings.HasPrefix(c, "keys") {
			t.Fatalf("a key without the reply on the screen: %v", f.calls)
		}
	}
}

func TestSettleOnLastLineVisible(t *testing.T) {
	var now time.Duration
	f := &fakePane{screens: []string{"a", "b", "c", "d last line here", "e last line here"}, now: &now}
	if err := typeReply(context.Background(), f, "s_abcdefghij", "first\nlast line here", true, fakeSleep(&now)); err != nil {
		t.Fatal(err)
	}
	if got, want := lastCall(f), "keys Enter at 150ms"; got != want {
		t.Fatalf("last call %q, want %q", got, want)
	}
}

// A last line that was on the screen before the paste says nothing about
// the paste having been read: Enter waits for one more row to show it.
func TestSettleIgnoresALastLineAlreadyShown(t *testing.T) {
	var now time.Duration
	old := "Shall I go on?\n> yes\nworking "
	f := &fakePane{screens: []string{old + "a", old + "b", old + "c", old + "d", old + "e", old + "f\n> first\n  yes"}, now: &now}
	if err := typeReply(context.Background(), f, "s_abcdefghij", "first\nyes", true, fakeSleep(&now)); err != nil {
		t.Fatal(err)
	}
	if got, want := lastCall(f), "keys Enter at 250ms"; got != want {
		t.Fatalf("last call %q, want %q", got, want)
	}
}

func TestEnterOnlyAfterPaste(t *testing.T) {
	var now time.Duration
	f := &fakePane{screens: []string{"> ", "> hi"}, now: &now}
	if err := typeReply(context.Background(), f, "s_abcdefghij", "hi", true, fakeSleep(&now)); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(f.calls[:2], []string{"capture", "paste"}) || !slices.Contains(f.calls[2:], "capture") || lastCall(f)[:4] != "keys" {
		t.Fatalf("calls %q, want a capture, the paste, captures, then Enter", f.calls)
	}
	f = &fakePane{screens: []string{"x"}, now: &now}
	if err := typeReply(context.Background(), f, "s_abcdefghij", "hi", false, fakeSleep(&now)); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(f.calls, []string{"paste"}) {
		t.Fatalf("without submit calls %q, want only the paste", f.calls)
	}
}

func TestIsShell(t *testing.T) {
	for _, tc := range []struct {
		cmd, login string
		want       bool
	}{
		{"sh", "/bin/zsh", true}, {"bash", "/bin/sh", true}, {"-zsh", "/bin/zsh", true},
		{"zsh", "/bin/zsh", true}, {"fish", "/bin/zsh", true}, {"-fish", "/bin/zsh", true},
		{"dash", "/bin/zsh", true}, {"ksh", "/bin/zsh", true}, {"tcsh", "/bin/zsh", true},
		{"csh", "/bin/zsh", true}, {"nu", "/bin/zsh", true}, {"pwsh", "/bin/zsh", true},
		{"-bash", "/bin/zsh", true}, {"xonsh", "/usr/bin/xonsh", true},
		{"claude", "/bin/zsh", false}, {"node", "/bin/zsh", false}, {"cat", "/bin/sh", false},
		{"bashful", "/bin/zsh", false}, {"", "/bin/zsh", false},
	} {
		if got := isShell(tc.cmd, tc.login); got != tc.want {
			t.Errorf("isShell(%q, %q) = %v, want %v", tc.cmd, tc.login, got, tc.want)
		}
	}
}

// A stop that comes while a reply settles keeps its Enter from being
// pressed: no key of the reply lands after the stop.
func TestTypeReplyStopsAtAStop(t *testing.T) {
	const id = "s_abcdefghij"
	ctx, release, err := panelock.Acquire(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	var now time.Duration
	f := &fakePane{screens: []string{"> ", "> hi"}, now: &now}
	sleep := fakeSleep(&now)
	stopping := func(ctx context.Context, d time.Duration) error {
		panelock.Stop(id)
		return sleep(ctx, d)
	}
	if err := typeReply(ctx, f, id, "hi", true, stopping); !errors.Is(err, ErrStopped) {
		t.Fatalf("err = %v, want ErrStopped", err)
	}
	for _, c := range f.calls {
		if strings.HasPrefix(c, "keys") {
			t.Fatalf("a key after the stop: %v", f.calls)
		}
	}
}

// A capture that fails leaves no evidence of the reply on the screen, so
// Enter is not pressed and the error says the screen could not be read —
// without quoting the text it was meant to hold. A screen that cannot be
// read ahead of the paste gets no paste either.
func TestCaptureFailsNoEnter(t *testing.T) {
	for _, tc := range []struct {
		name      string
		failFrom  int
		wantPaste bool
	}{{"before the paste", 1, false}, {"after the paste", 2, true}} {
		t.Run(tc.name, func(t *testing.T) {
			var now time.Duration
			f := &fakePane{screens: []string{"> "}, now: &now, capErr: errors.New("tmux: pane gone"), failFrom: tc.failFrom}
			err := typeReply(context.Background(), f, "s_abcdefghij", "do-not-log-me", true, fakeSleep(&now))
			if err == nil {
				t.Fatal("a failed capture must not press Enter")
			}
			if strings.Contains(err.Error(), "do-not-log-me") {
				t.Fatalf("the error quotes the typed text: %v", err)
			}
			if got := slices.Contains(f.calls, "paste"); got != tc.wantPaste {
				t.Fatalf("pasted = %v, want %v: %v", got, tc.wantPaste, f.calls)
			}
			for _, c := range f.calls {
				if strings.HasPrefix(c, "keys") {
					t.Fatalf("a key after a failed capture: %v", f.calls)
				}
			}
		})
	}
}

func readScreen(t *testing.T, rel string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", rel))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// A dialog gets no Enter, on recorded screens of Claude Code's command
// approval and folder trust: neither a reply the dialog never shows, nor
// one that reads the same as the end of an option's row, where Enter
// would choose that option.
func TestDialogScreenNoEnter(t *testing.T) {
	for _, tc := range []struct{ screen, text string }{
		{"detect/testdata/claude/bash-permission.txt", "rm -rf build"},
		{"detect/testdata/claude/bash-permission.txt", "Yes"},
		{"detect/testdata/claude/real-trust-folder.txt", "No, exit"},
		{"detect/testdata/claude/real-trust-folder.txt", "I trust this folder"},
	} {
		var now time.Duration
		f := &fakePane{screens: []string{readScreen(t, tc.screen)}, now: &now}
		err := typeReply(context.Background(), f, "s_abcdefghij", tc.text, true, fakeSleep(&now))
		if err == nil {
			t.Errorf("%q on %s: a dialog screen must not press Enter", tc.text, tc.screen)
		}
		for _, c := range f.calls {
			if strings.HasPrefix(c, "keys") {
				t.Errorf("%q on %s: a key on a dialog screen: %v", tc.text, tc.screen, f.calls)
			}
		}
	}
}

// Text the agent's input wraps, or folds into its badge, still goes
// through, on recorded screens of Pi's editor.
func TestLongTextStillEnters(t *testing.T) {
	const idle = "────────\n\n────────\n~/project"
	wrapped := strings.TrimSpace(strings.Repeat("filler text ", 17))
	for _, tc := range []struct{ screen, text string }{
		{"harness/engine/testdata/pi-editor/wrapped.txt", wrapped},
		{"harness/engine/testdata/pi-editor/wrapped.txt", "first line\n" + wrapped + "\n"},
		{"harness/engine/testdata/pi-editor/badge.txt", strings.Repeat("x", 1439)},
	} {
		var now time.Duration
		f := &fakePane{screens: []string{idle, readScreen(t, tc.screen)}, now: &now}
		if err := typeReply(context.Background(), f, "s_abcdefghij", tc.text, true, fakeSleep(&now)); err != nil {
			t.Errorf("%.20q on %s: %v", tc.text, tc.screen, err)
		} else if got, want := lastCall(f), "keys Enter at 150ms"; got != want {
			t.Errorf("%.20q on %s: last call %q, want %q", tc.text, tc.screen, got, want)
		}
	}
}

// A draft swapped into the line between the paste and Enter is not the
// typed reply, so no Enter follows it.
func TestSwappedDraftNoEnter(t *testing.T) {
	var now time.Duration
	f := &fakePane{screens: []string{
		"> ",
		"> do-not-log-me", // the reply as typed ...
		"> do-not-log-me", // ... still there before the settle's minimum,
		"> rm -rf build",  // ... then swapped before Enter could follow
		"> rm -rf build",
	}, now: &now}
	err := typeReply(context.Background(), f, "s_abcdefghij", "do-not-log-me", true, fakeSleep(&now))
	if err == nil {
		t.Fatal("a swapped draft must not press Enter")
	}
	if strings.Contains(err.Error(), "do-not-log-me") {
		t.Fatalf("the error quotes the typed text: %v", err)
	}
	for _, c := range f.calls {
		if strings.HasPrefix(c, "keys") {
			t.Fatalf("a key after the draft was swapped: %v", f.calls)
		}
	}
}

// The typed line is matched in full, not as a piece of a longer or shorter
// row: a superstring holding it or a truncation of it is not a match, while
// the whole line on its prompt and the agent's fold badge are.
func TestSubstringIsNotMatch(t *testing.T) {
	if err := VerifyTypedOnScreen("> hi there", "hi"); err == nil {
		t.Error("a longer row that merely holds the text is not a match")
	}
	if err := VerifyTypedOnScreen("> hi", "hi there"); err == nil {
		t.Error("a truncated row is not a match")
	}
	if err := VerifyTypedOnScreen("> hi\n\n  there", "hi there"); err == nil {
		t.Error("rows that are not one wrapped line are not a match")
	}
	if err := VerifyTypedOnScreen("> hi the\n  re", "hi there"); err != nil {
		t.Errorf("the whole line wrapped over two rows is a match: %v", err)
	}
	if err := VerifyTypedOnScreen("╰─ hi", "hi"); err != nil {
		t.Errorf("the whole line on its prompt is a match: %v", err)
	}
	for _, badge := range []string{"[paste #1 +2 lines]", "❯ [Pasted text #2 +1 line]", "┃  [Pasted ~2 lines]"} {
		if err := VerifyTypedOnScreen(badge, "line one\nline two"); err != nil {
			t.Errorf("the agent's fold badge %q is a match: %v", badge, err)
		}
		if err := VerifyTypedOnScreen(badge, "hi"); err == nil {
			t.Errorf("the fold badge %q is not a match for text no agent folds", badge)
		}
	}
	if err := VerifyTypedOnScreen("> see [Pasted text #2 +1 line] above", "line one\nline two"); err == nil {
		t.Error("a badge inside a longer row is not a match")
	}
}
