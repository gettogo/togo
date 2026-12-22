package procs

import (
	"errors"
	"os"
	"slices"
	"syscall"
	"testing"
)

// A pid whose process ended and whose number another process took is not
// signalled, nor is one that is gone.
func TestSignalOnlyTheProcessIdentified(t *testing.T) {
	var sent []int
	kill := func(pid int, _ syscall.Signal) error { sent = append(sent, pid); return nil }
	births := map[int]string{4001: "a", 4002: "later"}
	birth := func(pid int) (string, error) {
		if b, ok := births[pid]; ok {
			return b, nil
		}
		return "", errors.New("gone")
	}
	for _, p := range []Identity{{4001, "a"}, {4002, "b"}, {4003, "c"}, {4001, ""}, {1, "a"}, {-4001, "a"}} {
		p.signal(syscall.SIGKILL, false, birth, kill)
	}
	if !slices.Equal(sent, []int{4001}) {
		t.Fatalf("signalled %v, want only 4001", sent)
	}
}

func TestAliveIsThisProcess(t *testing.T) {
	p, err := Identify(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	if !p.Alive() {
		t.Error("this process does not count as alive")
	}
	if p.Birth += "x"; p.Alive() {
		t.Error("another birth counts as this process")
	}
}
