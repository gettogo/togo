package watch

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/wire"
)

// keys stands in for tmux's session_activity: when a client last sent
// input, to the whole second.
type keys struct {
	mu sync.Mutex
	at time.Time
}

func (k *keys) press(at time.Time) {
	k.mu.Lock()
	k.at = at.Truncate(time.Second)
	k.mu.Unlock()
}

func (k *keys) geometry(context.Context, string) (string, time.Time, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	return "80x24/1", k.at, nil
}

func newTypingHarness(t *testing.T, agent string) (*harness, *keys) {
	t.Helper()
	h := newAgentHarness(t, agent)
	k := &keys{}
	h.w.geometry = k.geometry
	// Past the start-up window, with the pane quiet, on a whole second.
	h.advance(time.Minute)
	h.w.Tick(context.Background())
	h.statuses, h.events = nil, nil
	return h, k
}

// echo is one signal d after the present, with the screen drawn first.
func (h *harness) echo(t *testing.T, d time.Duration, screen string) {
	t.Helper()
	h.advance(d)
	h.setScreen(screen)
	h.signal(t, wire.SignalOutput, "")
	h.w.Tick(context.Background())
}

// typeFor presses a key every second for d; the echo follows 300 ms later.
func (h *harness) typeFor(t *testing.T, k *keys, d time.Duration, screen func(i int) string) {
	t.Helper()
	for i := range int(d / time.Second) {
		k.press(h.w.now())
		h.echo(t, 300*time.Millisecond, screen(i))
		h.advance(700 * time.Millisecond)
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

func (h *harness) wantWorkThenDone(t *testing.T) {
	t.Helper()
	if len(h.statuses) < 1 || h.statuses[0] != sid+":working" {
		t.Fatalf("statuses = %v, want working", h.statuses)
	}
	if len(h.events) != 1 || h.events[0].Level != wire.LevelDone {
		t.Fatalf("events = %+v, want one done", h.events)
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
// at a time, is not work.
func TestTypedPromptInInputBoxIsNotWork(t *testing.T) {
	for _, agent := range []string{"opencode", "gemini"} {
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

// A key just before a second ends, and its echo after the next second ends:
// tmux's whole-second stamp does not let that read as two seconds of work.
func TestEchoAcrossSecondBoundaryIsNotWork(t *testing.T) {
	h, k := newTypingHarness(t, "")
	h.advance(990 * time.Millisecond)
	k.press(h.w.now())
	h.echo(t, 1020*time.Millisecond, "typed\n")
	h.quiet(t)
	h.wantNoWork(t)
}

// Output with no input near it is work, and its end gets a done.
func TestOutputWithoutInputStillCounts(t *testing.T) {
	for _, agent := range []string{"", "opencode"} {
		t.Run("agent="+agent, func(t *testing.T) {
			h, k := newTypingHarness(t, agent)
			k.press(h.w.now().Add(-time.Hour))
			for i := range 14 { // a coding agent's screen read is throttled
				h.echo(t, time.Second, fmt.Sprintf("building %d\n", i))
			}
			h.quiet(t)
			h.wantWorkThenDone(t)
		})
	}
}

// A turn started with Enter reads working about three seconds later, so
// one that ran 3.5 s still gets its done.
func TestShortTurnAfterEnterGetsDone(t *testing.T) {
	h, k := newTypingHarness(t, "")
	k.press(h.w.now()) // Enter, on a whole second
	for i := range 4 { // output at 0, 1, 2 and 3 s of a 3.5 s turn
		h.echo(t, 0, fmt.Sprintf("reply %d\n", i))
		h.advance(time.Second)
	}
	if len(h.statuses) != 1 || h.statuses[0] != sid+":working" {
		t.Fatalf("statuses = %v, want working by the end of the turn", h.statuses)
	}
	h.quiet(t)
	h.wantWorkThenDone(t)
}

// Output that goes on while the user types reads working once it has run
// two seconds past the last key, and typing over work in progress neither
// ends nor restarts it.
func TestOutputWhileTypingStillCounts(t *testing.T) {
	h, k := newTypingHarness(t, "")
	h.typeFor(t, k, 3*time.Second, func(i int) string { return fmt.Sprintf("typed %d\n", i) })
	h.wantNoWork(t)
	for i := range 6 { // keys stopped, the program prints on
		h.echo(t, time.Second, fmt.Sprintf("output %d\n", i))
	}
	if len(h.statuses) != 1 || h.statuses[0] != sid+":working" {
		t.Fatalf("statuses = %v, want working", h.statuses)
	}
	h.typeFor(t, k, 4*time.Second, func(i int) string { return fmt.Sprintf("more %d\n", i) })
	if len(h.statuses) != 1 || len(h.events) != 0 {
		t.Fatalf("statuses=%v events=%v, want still one working and no done", h.statuses, h.events)
	}
	h.quiet(t)
	h.wantWorkThenDone(t)
}

// Input every second (the wheel, focus changes) holds a run of output back
// from working: with gaps under three seconds between inputs it is never
// two seconds past the last one. Once the input stops, the output that goes
// on reads working.
func TestContinuousInputHoldsWorkOffUntilItStops(t *testing.T) {
	h, k := newTypingHarness(t, "")
	for i := range 10 {
		k.press(h.w.now())
		h.echo(t, 400*time.Millisecond, fmt.Sprintf("output %d\n", i))
		h.advance(600 * time.Millisecond)
	}
	h.wantNoWork(t)
	for i := range 4 {
		h.echo(t, time.Second, fmt.Sprintf("output %d\n", 10+i))
	}
	if len(h.statuses) != 1 || h.statuses[0] != sid+":working" {
		t.Fatalf("statuses = %v, want working after the input stopped", h.statuses)
	}
	h.quiet(t)
	h.wantWorkThenDone(t)
}

// With no way to read input, output counts as before.
func TestNoInputReadingReadsAsBefore(t *testing.T) {
	h, _ := newTypingHarness(t, "")
	h.w.geometry = func(context.Context, string) (string, time.Time, error) {
		return "80x24/1", time.Time{}, nil
	}
	h.work(t)
	if len(h.statuses) != 1 {
		t.Fatalf("statuses = %v, want working", h.statuses)
	}
	h.w.geometry = func(context.Context, string) (string, time.Time, error) {
		return "", time.Time{}, fmt.Errorf("tmux gone")
	}
	h.quiet(t)
	h.work(t)
	h.quiet(t)
	if len(h.events) == 0 {
		t.Fatal("want a done")
	}
}
