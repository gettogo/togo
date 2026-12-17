package terminal

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// A start is kept per birth over restarts, a new birth on the same pid
// never shares it, a process with no birth is left as read, and what is
// kept for processes gone is dropped.
func TestStartsAreKeptPerBirth(t *testing.T) {
	path := filepath.Join(t.TempDir(), "run", "agent-starts.json")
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
	s := NewStarts(path)
	if other := s.Of(Incarnation{PID: 7, Started: at, Birth: "b:2"}); other.Started.Equal(first.Started) || generation("s", other) == generation("s", first) {
		t.Fatalf("another birth shares the start %v", other.Started)
	}
	if raw := s.Of(Incarnation{PID: 8, Started: at}); !raw.Started.Equal(at) {
		t.Fatalf("a process with no birth read %v", raw.Started)
	}
	s.Forget(func(int, string) bool { return false })
	if got := NewStarts(path).Of(Incarnation{PID: 7, Started: at.Add(time.Hour), Birth: "b:1"}); !got.Started.Equal(at.Add(time.Hour)) {
		t.Fatalf("a start of a process gone was kept: %v", got.Started)
	}
}
