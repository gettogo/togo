package terminal

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func startsFile(t *testing.T) string {
	return filepath.Join(t.TempDir(), "run", "agent-starts.json")
}

// A start is kept per birth over restarts, and a process with no birth is
// left as read.
func TestStartsAreKeptPerBirth(t *testing.T) {
	path := startsFile(t)
	at := t0.Add(7 * time.Second)
	first := NewStarts(path).Of(Incarnation{PID: 7, Started: at, Birth: "b:1"})
	for i, shift := range []time.Duration{time.Second, -time.Second} {
		if got := NewStarts(path).Of(Incarnation{PID: 7, Started: at.Add(shift), Birth: "b:1"}); !got.Started.Equal(first.Started) {
			t.Fatalf("restart %d: start %v, want %v", i, got.Started, first.Started)
		}
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("the kept starts: %v, %v", info, err)
	}
	if raw := NewStarts(path).Of(Incarnation{PID: 8, Started: at}); !raw.Started.Equal(at) {
		t.Fatalf("a process with no birth read %v", raw.Started)
	}
}

// The helper stops; pid 7 is given to another process whose wall start
// reads the same; the helper starts again, once at once and once after a
// restart in which the pid ran nothing. Each time the other process gets
// a start of its own, and with it another generation.
func TestAPidGivenAgainWhileTheHelperWasDown(t *testing.T) {
	at := t0.Add(7 * time.Second)
	for _, between := range []int{0, 1} {
		path := startsFile(t)
		first := NewStarts(path).Of(Incarnation{PID: 7, Started: at, Birth: "b:1"})
		for range between {
			NewStarts(path).Of(Incarnation{PID: 9, Started: at, Birth: "b:9"})
		}
		other := NewStarts(path).Of(Incarnation{PID: 7, Started: at, Birth: "b:2"})
		if other.Started.Equal(first.Started) || generation("s", other) == generation("s", first) {
			t.Fatalf("%d restarts between: the other process shares the start %v", between, other.Started)
		}
	}
}

// Past the cap the oldest start goes first, and a process looked up in
// this helper is kept while one that was not can go.
func TestStartsAreCapped(t *testing.T) {
	old := maxStarts
	maxStarts = 2
	t.Cleanup(func() { maxStarts = old })
	path := startsFile(t)
	inc := func(pid int, sec int) Incarnation {
		return Incarnation{PID: pid, Started: t0.Add(time.Duration(sec) * time.Second), Birth: "b:" + string(rune('0'+pid))}
	}
	s := NewStarts(path)
	s.Of(inc(1, 1))
	s.Of(inc(2, 2))
	s.Of(inc(3, 3)) // pid 1 has the oldest start: it goes

	s = NewStarts(path) // a restart: only pid 3 runs and is looked up
	s.Of(inc(3, 3))
	s.Of(inc(4, 4)) // pid 2 goes, though pid 3 is older
	moved := func(pid, sec int) bool {
		in := inc(pid, sec)
		in.Started = in.Started.Add(time.Hour)
		return !NewStarts(path).Of(in).Started.Equal(inc(pid, sec).Started)
	}
	if moved(3, 3) || moved(4, 4) {
		t.Fatal("a process looked up, or the newest, lost its start")
	}
	if !moved(2, 2) {
		t.Fatal("past the cap pid 2 was kept")
	}
}
