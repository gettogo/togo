package watch

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/wire"
)

// keys is a stand-in for tmux's client_activity: the time a client last
// sent input, to the second.
type keys struct {
	mu sync.Mutex
	at time.Time
}

func (k *keys) press(at time.Time) {
	k.mu.Lock()
	k.at = at.Truncate(time.Second)
	k.mu.Unlock()
}

func (k *keys) read(context.Context, string) (time.Time, bool, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.at, !k.at.IsZero(), nil
}

func newTypingHarness(t *testing.T, agent string) (*harness, *keys) {
	t.Helper()
	h := newAgentHarness(t, agent)
	k := &keys{}
	h.w.clientInput = k.read
	// Past the start-up window, with the pane quiet.
	h.advance(time.Minute)
	h.w.Tick(context.Background())
	h.statuses, h.events = nil, nil
	return h, k
}

// typeFor sends one echo signal a second for d, a key pressed before each,
// drawing screen(i) after it.
func (h *harness) typeFor(t *testing.T, k *keys, d time.Duration, screen func(i int) string) {
	t.Helper()
	for i := range int(d / time.Second) {
		k.press(h.w.now())
		h.setScreen(screen(i))
		h.signal(t, wire.SignalOutput, "")
		h.advance(time.Second)
		h.w.Tick(context.Background())
	}
}

func (h *harness) quiet(t *testing.T) {
	t.Helper()
	h.advance(30 * time.Second)
	h.w.Tick(context.Background())
	h.w.Tick(context.Background())
}

func (h *harness) wantNoWork(t *testing.T) {
	t.Helper()
	if len(h.statuses) != 0 || len(h.events) != 0 {
		t.Fatalf("statuses=%v events=%v, want none", h.statuses, h.events)
	}
}

// A long command typed at a shell prompt wraps and fills the screen row by
// row; it is not work and its silence is not a done.
func TestTypedShellCommandIsNotWork(t *testing.T) {
	for _, agent := range []string{"", "shell"} {
		t.Run("agent="+agent, func(t *testing.T) {
			h, k := newTypingHarness(t, agent)
			cmd := "$ "
			h.typeFor(t, k, 12*time.Second, func(i int) string {
				cmd += "echo-a-very-long-argument-"
				return "last login\n" + cmd + "\n"
			})
			h.quiet(t)
			h.wantNoWork(t)
		})
	}
}

// Typing in a coding agent's input box, including a box that grows a line
// at a time, is not work, with or without a working indicator.
func TestTypedPromptInInputBoxIsNotWork(t *testing.T) {
	for _, agent := range []string{"opencode", "gemini", "claude", "codex"} {
		t.Run(agent, func(t *testing.T) {
			h, k := newTypingHarness(t, agent)
			h.typeFor(t, k, 10*time.Second, func(i int) string {
				body := ""
				for l := 0; l <= i/3; l++ {
					body += fmt.Sprintf("│ line %d of my question %d │\n", l, i)
				}
				return "history\n╭────╮\n" + body + "╰────╯\n  ? for shortcuts\n"
			})
			h.quiet(t)
			h.wantNoWork(t)
		})
	}
}

// A paste is one burst of echo right after one input.
func TestPastedTextIsNotWork(t *testing.T) {
	h, k := newTypingHarness(t, "opencode")
	k.press(h.w.now())
	for i := range 4 {
		h.setScreen(fmt.Sprintf("╭────╮\n│ pasted %d │\n╰────╯\n", i))
		h.signal(t, wire.SignalOutput, "")
		h.advance(time.Second)
		h.w.Tick(context.Background())
	}
	h.quiet(t)
	h.wantNoWork(t)
}

// Output with no input near it is still work, and its end still gets a
// done: the typing rule hides nothing the program printed alone.
func TestOutputWithoutTypingStillCounts(t *testing.T) {
	for _, agent := range []string{"", "opencode"} {
		t.Run("agent="+agent, func(t *testing.T) {
			h, k := newTypingHarness(t, agent)
			k.press(h.w.now().Add(-time.Hour))
			for i := range 14 { // a coding agent's screen read is throttled
				h.setScreen(fmt.Sprintf("building %d\n", i))
				h.signal(t, wire.SignalOutput, "")
				h.advance(time.Second)
				h.w.Tick(context.Background())
			}
			h.quiet(t)
			if len(h.statuses) < 1 || h.statuses[0] != sid+":working" {
				t.Fatalf("statuses = %v, want working", h.statuses)
			}
			if len(h.events) != 1 || h.events[0].Level != wire.LevelDone {
				t.Fatalf("events = %+v, want one done", h.events)
			}
		})
	}
}

// A program that goes on printing after the user typed is working once the
// keys stop, and a program already working stays working while keys go in.
func TestOutputWhileTypingStillCounts(t *testing.T) {
	h, k := newTypingHarness(t, "")
	h.typeFor(t, k, 3*time.Second, func(i int) string { return fmt.Sprintf("typed %d\n", i) })
	h.wantNoWork(t)
	for i := range 6 { // keys stopped, the program prints on
		h.setScreen(fmt.Sprintf("output %d\n", i))
		h.signal(t, wire.SignalOutput, "")
		h.advance(time.Second)
		h.w.Tick(context.Background())
	}
	if len(h.statuses) != 1 || h.statuses[0] != sid+":working" {
		t.Fatalf("statuses = %v, want working", h.statuses)
	}
	// Typing over running work does not end or restart it.
	h.typeFor(t, k, 4*time.Second, func(i int) string { return fmt.Sprintf("more %d\n", i) })
	if len(h.statuses) != 1 || len(h.events) != 0 {
		t.Fatalf("statuses=%v events=%v, want still one working and no done", h.statuses, h.events)
	}
	h.quiet(t)
	if len(h.events) != 1 || h.events[0].Level != wire.LevelDone {
		t.Fatalf("events = %+v, want one done", h.events)
	}
}

// A turn started with Enter after typing is still work and still done.
func TestTurnAfterTypingGetsDone(t *testing.T) {
	h, k := newTypingHarness(t, "")
	h.typeFor(t, k, 3*time.Second, func(i int) string { return fmt.Sprintf("typed %d\n", i) })
	for i := range 8 {
		h.setScreen(fmt.Sprintf("reply %d\n", i))
		h.signal(t, wire.SignalOutput, "")
		h.advance(time.Second)
		h.w.Tick(context.Background())
	}
	h.quiet(t)
	if len(h.events) != 1 || h.events[0].Level != wire.LevelDone {
		t.Fatalf("events = %+v, want one done", h.events)
	}
}

// With no client attached or no way to read input, output counts as before.
func TestNoClientInputReadsAsBefore(t *testing.T) {
	h, _ := newTypingHarness(t, "")
	h.w.clientInput = func(context.Context, string) (time.Time, bool, error) {
		return time.Time{}, false, nil
	}
	h.work(t)
	if len(h.statuses) != 1 {
		t.Fatalf("statuses = %v, want working", h.statuses)
	}
	h.w.clientInput = func(context.Context, string) (time.Time, bool, error) {
		return time.Time{}, false, fmt.Errorf("tmux gone")
	}
	h.quiet(t)
	h.work(t)
	h.quiet(t)
	if len(h.events) == 0 {
		t.Fatal("want a done")
	}
}
