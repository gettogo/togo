package procs

import (
	"os"
	"os/exec"
	"testing"
	"time"
)

// moveBoot has the kernel report a boot time moved by d, as it does after
// the clock was set, until the test ends.
func moveBoot(t *testing.T, d time.Duration) {
	t.Helper()
	old := bootTime
	real, err := old()
	if err != nil {
		t.Fatal(err)
	}
	bootTime = func() (int64, error) { return real + int64(d/time.Second), nil }
	t.Cleanup(func() { bootTime = old })
}

func birthOf(t *testing.T, pid int) string {
	t.Helper()
	b, err := Birth(pid)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func startOf(t *testing.T, pid int) time.Time {
	t.Helper()
	at, err := Started(pid)
	if err != nil {
		t.Fatal(err)
	}
	return at
}

// The clock is set by a second between two looks at one process, and
// again before the helper's next process looks: its birth stays, so it is
// the same process; its start is shown by the clock as it is now.
func TestABirthStaysWhenTheClockIsSet(t *testing.T) {
	pid := os.Getpid()
	first, before := birthOf(t, pid), startOf(t, pid)
	moveBoot(t, time.Second)
	if got := birthOf(t, pid); got != first {
		t.Fatalf("the birth moved from %s to %s", first, got)
	}
	if got := startOf(t, pid); !got.Equal(before.Add(time.Second)) {
		t.Fatalf("the start reads %v, want %v by the clock as it is", got, before.Add(time.Second))
	}
}

// The machine booted with its clock a year behind and the clock was set
// after the helper started. An agent started then reads its true start,
// within the slack journals are matched with.
func TestAStartAfterTheClockWasSetIsRight(t *testing.T) {
	real := bootTime
	moveBoot(t, -365*24*time.Hour)
	startOf(t, os.Getpid())
	bootTime = real
	cmd := exec.Command("sleep", "5")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer cmd.Process.Kill()
	if d := time.Since(startOf(t, cmd.Process.Pid)); d < -2*time.Second || d > 2*time.Second {
		t.Fatalf("an agent started now reads a start %v ago", d)
	}
}
