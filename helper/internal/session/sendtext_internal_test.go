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

const (
	testPane    = "s_abcdefghij"
	testProgram = "agent"
)

// fakePane records calls in order and serves screens from a script, one
// per capture; past the end it repeats the last. The first capture is the
// one ahead of the paste. With capErr, captures fail from the one numbered
// failFrom on (all of them when it is zero).
type fakePane struct {
	screens  []string
	calls    []string
	now      time.Duration
	capErr   error
	failFrom int
	// captureTakes is how long one capture takes on the clock.
	captureTakes time.Duration
	// program names the pane's foreground program after so many
	// captures; nil keeps the one the reply was let through for.
	program func(captures int) string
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
	f.now += f.captureTakes
	n := countOf(f.calls, "capture")
	if f.capErr != nil && n >= f.failFrom {
		return "", f.capErr
	}
	return f.screens[min(len(f.screens), n)-1], nil
}

func (f *fakePane) PaneCommand(context.Context, string) (string, error) {
	if f.program != nil {
		return f.program(countOf(f.calls, "capture")), nil
	}
	return testProgram, nil
}

func (f *fakePane) clock() replyClock {
	return replyClock{
		now:   func() time.Time { return time.Unix(0, 0).Add(f.now) },
		sleep: func(_ context.Context, d time.Duration) error { f.now += d; return nil },
	}
}

// reply types text into the pane of agent with Enter asked for.
func (f *fakePane) reply(agent, text string) error {
	return typeReply(context.Background(), f, typedInto{id: testPane, agent: agent, command: testProgram}, text, true, f.clock())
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

func lastCall(f *fakePane) string { return f.calls[len(f.calls)-1] }

// noEnter fails the test when a key reached the pane or err is not a
// *WithheldError, and returns the error's message.
func noEnter(t *testing.T, f *fakePane, err error) string {
	t.Helper()
	for _, c := range f.calls {
		if strings.HasPrefix(c, "keys") {
			t.Fatalf("a key reached the pane: %v", f.calls)
		}
	}
	withheld, ok := errors.AsType[*WithheldError](err)
	if !ok {
		t.Fatalf("err = %v, want a *WithheldError that says why Enter was not pressed", err)
	}
	return withheld.Message
}

func TestSettleFast(t *testing.T) {
	f := &fakePane{screens: []string{"> ", "> hi", "> hi"}}
	if err := f.reply("claude", "hi"); err != nil {
		t.Fatal(err)
	}
	// The reply shows from the first interval, so Enter waits only for
	// the minimum, rounded up to whole intervals.
	if got, want := lastCall(f), "keys Enter at 150ms"; got != want {
		t.Fatalf("last call %q, want %q", got, want)
	}
}

func TestSettleNeverSettles(t *testing.T) {
	screens := make([]string, 60)
	for i := range screens {
		screens[i] = "spinner " + string(rune('a'+i%26))
	}
	f := &fakePane{screens: screens}
	msg := noEnter(t, f, f.reply("claude", "hi"))
	if !strings.Contains(msg, "does not show") {
		t.Fatalf("message %q does not say the screen never showed the text", msg)
	}
	if f.now != settleMax {
		t.Fatalf("gave up after %v, want %v", f.now, settleMax)
	}
}

// The wait for the reply to show ends by the clock: a pane whose captures
// are slow is not read forty times over.
func TestSettleIsBoundedByTheClock(t *testing.T) {
	f := &fakePane{screens: []string{"> ", "spinner"}, captureTakes: 700 * time.Millisecond}
	noEnter(t, f, f.reply("claude", "hi"))
	if n := countOf(f.calls, "capture"); n != 4 {
		t.Fatalf("%d captures in %v, want the one before the paste and three after: the third ends past %v", n, f.now, settleMax)
	}
}

// When reads in time were judged and only the last one ran over the
// wait, the caller hears what those showed. A slow machine must not turn
// "the screen does not show the text" into "reading was slow".
func TestALateLastReadSaysWhatTheTimelyOnesShowed(t *testing.T) {
	f := &fakePane{screens: []string{"> ", "spinner"}, captureTakes: 700 * time.Millisecond}
	if msg := noEnter(t, f, f.reply("claude", "hi")); !strings.Contains(msg, "does not show") {
		t.Fatalf("message %q, want what the reads in time showed", msg)
	}
	// With no read in time there is nothing else to say.
	f = &fakePane{screens: []string{"> ", "spinner"}, captureTakes: settleMax + time.Second}
	if msg := noEnter(t, f, f.reply("claude", "hi")); !strings.Contains(msg, "took longer than the whole wait") {
		t.Fatalf("message %q, want that reading took longer than the wait", msg)
	}
}

// Every line of a reply must show, in order, not its last line alone.
func TestEveryLineOfTheReplyMustShow(t *testing.T) {
	const text = "first\nlast line here"
	f := &fakePane{screens: []string{"> ", "> first\n  last line here"}}
	if err := f.reply("claude", text); err != nil {
		t.Fatalf("both lines under the input's mark: %v", err)
	}
	if got, want := lastCall(f), "keys Enter at 150ms"; got != want {
		t.Fatalf("last call %q, want %q", got, want)
	}
	// An agent that joins a paste's lines shows them as one.
	f = &fakePane{screens: []string{"> ", "> first last line here"}}
	if err := f.reply("goose", text); err != nil {
		t.Fatalf("both lines joined on the input's row: %v", err)
	}
	for _, after := range []string{"> last line here", "> other\n  last line here", "> first\n\n  last line here"} {
		f = &fakePane{screens: []string{"> ", after}}
		if msg := noEnter(t, f, f.reply("claude", text)); !strings.Contains(msg, "only in part") {
			t.Errorf("screen %q: message %q does not say the text shows only in part", after, msg)
		}
	}
}

// A last line that was on the screen before the paste says nothing about
// the paste having been read: Enter waits for one more row to show it.
func TestSettleIgnoresALastLineAlreadyShown(t *testing.T) {
	old := "I can go on.\n> yes\n> "
	f := &fakePane{screens: []string{old, old, old, old, old, "I can go on.\n> yes\n> first\n  yes"}}
	if err := f.reply("claude", "first\nyes"); err != nil {
		t.Fatal(err)
	}
	if got, want := lastCall(f), "keys Enter at 250ms"; got != want {
		t.Fatalf("last call %q, want %q", got, want)
	}
	// The same reply as the turn before: its row is on the screen both
	// before and after, and never a second one.
	f = &fakePane{screens: []string{old + "a"}}
	if msg := noEnter(t, f, f.reply("claude", "yes")); !strings.Contains(msg, "already stood before") {
		t.Fatalf("message %q does not say the text only shows where it was before", msg)
	}
}

func TestEnterOnlyAfterPaste(t *testing.T) {
	f := &fakePane{screens: []string{"> ", "> hi"}}
	if err := f.reply("claude", "hi"); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(f.calls[:2], []string{"capture", "paste"}) || !slices.Contains(f.calls[2:], "capture") || lastCall(f)[:4] != "keys" {
		t.Fatalf("calls %q, want a capture, the paste, captures, then Enter", f.calls)
	}
	f = &fakePane{screens: []string{"x"}}
	if err := typeReply(context.Background(), f, typedInto{id: testPane, command: testProgram}, "hi", false, f.clock()); err != nil {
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
	const id = testPane
	ctx, release, err := panelock.Acquire(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	f := &fakePane{screens: []string{"> ", "> hi"}}
	clock := f.clock()
	sleep := clock.sleep
	clock.sleep = func(ctx context.Context, d time.Duration) error {
		panelock.Stop(id)
		return sleep(ctx, d)
	}
	if err := typeReply(ctx, f, typedInto{id: id, command: testProgram}, "hi", true, clock); !errors.Is(err, ErrStopped) {
		t.Fatalf("err = %v, want ErrStopped", err)
	}
	for _, c := range f.calls {
		if strings.HasPrefix(c, "keys") {
			t.Fatalf("a key after the stop: %v", f.calls)
		}
	}
}

// A capture that fails leaves no evidence of the reply on the screen, so
// Enter is not pressed and the error says the screen could not be read,
// without quoting the text it was meant to hold. A screen that cannot be
// read ahead of the paste gets no paste either.
func TestCaptureFailsNoEnter(t *testing.T) {
	for _, tc := range []struct {
		name      string
		failFrom  int
		wantPaste bool
	}{{"before the paste", 1, false}, {"after the paste", 2, true}} {
		t.Run(tc.name, func(t *testing.T) {
			gone := errors.New("tmux: pane gone")
			f := &fakePane{screens: []string{"> "}, capErr: gone, failFrom: tc.failFrom}
			err := f.reply("claude", "do-not-log-me")
			msg := noEnter(t, f, err)
			if !strings.Contains(msg, "could not be read") || strings.Contains(err.Error(), "do-not-log-me") {
				t.Fatalf("message %q: want the unread screen named and the text not quoted", msg)
			}
			if !errors.Is(err, gone) {
				t.Fatalf("err = %v does not carry the failed read", err)
			}
			if got := slices.Contains(f.calls, "paste"); got != tc.wantPaste {
				t.Fatalf("pasted = %v, want %v: %v", got, tc.wantPaste, f.calls)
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

// typedScreens reads a recorded pair from testdata/typed: the screen
// before a paste and the one after it.
func typedScreens(t *testing.T, name string) (before, after string) {
	t.Helper()
	return readScreen(t, "session/testdata/typed/"+name+"-before.txt"), readScreen(t, "session/testdata/typed/"+name+"-after.txt")
}

// A dialog that is up gets no paste, on recorded screens of Claude Code's
// command approval and folder trust: what is typed there answers it.
func TestDialogScreenNoPaste(t *testing.T) {
	for _, tc := range []struct{ screen, text string }{
		{"detect/testdata/claude/bash-permission.txt", "rm -rf build"},
		{"detect/testdata/claude/bash-permission.txt", "Yes"},
		{"detect/testdata/claude/real-trust-folder.txt", "No, exit"},
		{"detect/testdata/claude/real-trust-folder.txt", "I trust this folder"},
	} {
		f := &fakePane{screens: []string{readScreen(t, tc.screen)}}
		msg := noEnter(t, f, f.reply("claude", tc.text))
		if slices.Contains(f.calls, "paste") || !strings.Contains(msg, "dialog") {
			t.Errorf("%q on %s: calls %v, message %q; want no paste and the dialog named", tc.text, tc.screen, f.calls, msg)
		}
	}
}

// A dialog that takes the screen after the paste gets no Enter, though the
// screen before the paste was the agent's idle input and the dialog draws a
// row that ends with the reply. "1. Yes" stands in the dialog after the
// same mark the input line has: only the dialog itself tells them apart.
func TestDialogSwappedInNoEnter(t *testing.T) {
	idle, _ := typedScreens(t, "claude-long")
	for _, tc := range []struct{ dialog, text string }{
		{"detect/testdata/claude/bash-permission.txt", "Yes"},
		{"detect/testdata/claude/bash-permission.txt", "1. Yes"},
		{"detect/testdata/claude/real-trust-folder.txt", "No, exit"},
		{"detect/testdata/claude/real-trust-folder.txt", "Yes, I trust this folder"},
	} {
		dialog := readScreen(t, tc.dialog)
		if NewTypedCheck("claude", idle, tc.text).had != 0 {
			t.Fatalf("%q: the idle screen already shows the reply; the test proves nothing", tc.text)
		}
		f := &fakePane{screens: []string{idle, dialog}}
		if msg := noEnter(t, f, f.reply("claude", tc.text)); !slices.Contains(f.calls, "paste") || !strings.Contains(msg, "dialog") {
			t.Errorf("%q then %s: calls %v, message %q; want the paste, no Enter and the dialog named", tc.text, tc.dialog, f.calls, msg)
		}
		// The reply showed in the input first, and then the dialog came.
		f = &fakePane{screens: []string{idle, strings.Replace(idle, `Try "fix lint errors"`, tc.text, 1), dialog}}
		if !strings.Contains(f.screens[1], "❯\u00a0"+tc.text+"\n") {
			t.Fatal("the idle screen has no input line to type into")
		}
		noEnter(t, f, f.reply("claude", tc.text))
	}
}

// A program that took the pane's foreground after the paste (the agent
// ended into its shell, or opened an editor) gets no Enter.
func TestAnotherProgramNoEnter(t *testing.T) {
	f := &fakePane{screens: []string{"> ", "> hi"}, program: func(captures int) string {
		if captures > 1 {
			return "zsh"
		}
		return testProgram
	}}
	if msg := noEnter(t, f, f.reply("claude", "hi")); !strings.Contains(msg, "another program") {
		t.Fatalf("message %q does not name the other program", msg)
	}
}

// The program read that follows the last screen read takes time too: an
// answer that comes after the whole wait presses nothing; one that comes
// exactly at its end still decides.
func TestSettleProgramReadLate(t *testing.T) {
	f := &fakePane{screens: []string{"> ", "> review"}}
	f.program = func(int) string { f.now += settleMax; return testProgram }
	noEnter(t, f, f.reply("claude", "review"))

	f = &fakePane{screens: []string{"> ", "> review"}}
	f.program = func(int) string { f.now = settleMax; return testProgram }
	if err := f.reply("claude", "review"); err != nil {
		t.Fatal(err)
	}
	if got, want := lastCall(f), "keys Enter at "+settleMax.String(); got != want {
		t.Fatalf("last call %q, want %q", got, want)
	}
}
