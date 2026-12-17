package preview

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"
)

// TestHandStartedHelperKeepsTheSandbox kills the preview's helper and
// starts it again by hand with the contract's environment, as the ready
// line promises it can be. Down cannot prove which process that is: it
// must refuse, name the lock, keep the sandbox, and work once the hand-
// started helper stopped.
func TestHandStartedHelperKeepsTheSandbox(t *testing.T) {
	f := buildAll(t)
	r, _ := f.runUp(t, 1)
	m, err := checkLayout(r.Sandbox)
	if err != nil {
		t.Fatal(err)
	}
	first := helperOf(t, r.Sandbox)
	signalIfSame(first, syscall.SIGKILL)
	for deadline := time.Now().Add(20 * time.Second); holdsLock(m); time.Sleep(100 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the killed helper's lock never came free")
		}
	}
	hand := exec.Command(f.togoBin, "daemon")
	hand.Env = envList(r.Env)
	hand.Dir = r.Env["HOME"]
	if err := hand.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { _ = hand.Wait(); close(done) }()
	defer func() { _ = hand.Process.Kill(); <-done }()
	for deadline := time.Now().Add(60 * time.Second); !socketAnswers(r.Socket); time.Sleep(200 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the hand-started helper never answered")
		}
	}
	out, err := exec.Command(f.bin, "down", "--sandbox", r.Sandbox).CombinedOutput()
	if err == nil || !strings.Contains(string(out), "started by hand") || !strings.Contains(string(out), m.lockPath()) {
		t.Errorf("down with a hand-started helper: %v\n%s", err, out)
	}
	if _, err := os.Stat(m.markerPath()); err != nil {
		t.Fatalf("down removed the sandbox: %v", err)
	}
	select {
	case <-done:
		t.Fatal("down stopped the helper it could not prove")
	default:
	}
	_ = hand.Process.Signal(syscall.SIGTERM)
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("the hand-started helper did not stop")
	}
	f.down(t, r.Sandbox)
	assertGone(t, r)
}

// TestLauncherTakesDownOnlyItsOwnRun: launcher A is ready; A's sandbox
// is taken down from outside while A is held still; B is brought up
// under the very same path; then A gets SIGTERM. A must not touch B.
func TestLauncherTakesDownOnlyItsOwnRun(t *testing.T) {
	f := buildAll(t)
	r, a := f.runUp(t, 1)
	a.signal(syscall.SIGSTOP)
	f.down(t, r.Sandbox)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	b, err := Up(ctx, Options{Root: r.Sandbox, PreviewBin: f.bin, TogoBin: f.togoBin,
		PiBin: f.piBin, StandinBin: f.standinBin, Jobs: DefaultJobs()[:1], NoSweep: true})
	if err != nil {
		a.signal(syscall.SIGCONT)
		t.Fatalf("B under the same path: %v", err)
	}
	defer func() { _ = DownRun(context.Background(), b.Root(), b.Run(), nil) }()
	// Continued first: macOS drops a SIGTERM sent to a stopped process.
	a.signal(syscall.SIGCONT)
	time.Sleep(200 * time.Millisecond)
	a.signal(syscall.SIGTERM)
	select {
	case <-a.done:
	case <-time.After(3 * time.Minute):
		t.Fatal("launcher A never exited")
	}
	m, err := checkLayout(r.Sandbox)
	if err != nil || m.Run != b.Run() {
		t.Fatalf("A took B's sandbox: %v", err)
	}
	if !socketAnswers(r.Socket) {
		t.Error("A stopped B's helper")
	}
	if err := DownRun(context.Background(), b.Root(), b.Run(), nil); err != nil {
		t.Fatal(err)
	}
	assertGone(t, r)
}
