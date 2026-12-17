package preview

import (
	"context"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"
)

// TestLockHolderProcess is not a test: it is the process other tests
// start to hold a sandbox's lock, as a helper started by hand would.
func TestLockHolderProcess(t *testing.T) {
	lock := os.Getenv("PREVIEW_TEST_HOLD_LOCK")
	if lock == "" {
		t.Skip("only run as a child of the identity tests")
	}
	f, err := os.OpenFile(lock, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		os.Exit(3)
	}
	// The test asks whether the lock is held by taking it for a moment,
	// so a first try may meet that.
	for deadline := time.Now().Add(5 * time.Second); unixFlockNB(f.Fd()) != nil; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			os.Exit(4)
		}
	}
	// Not select {}: with nothing left to run, Go ends the process as a
	// deadlock. The file stays open, and with it the lock, until then.
	time.Sleep(10 * time.Minute)
	_ = f.Close()
}

// holdLock starts a process that holds the sandbox's lock until stopped.
func holdLock(t *testing.T, m *markerFile) (stop func()) {
	t.Helper()
	holder := exec.Command(os.Args[0], "-test.run=^TestLockHolderProcess$", "--", "daemon")
	holder.Env = append(os.Environ(), "PREVIEW_TEST_HOLD_LOCK="+m.lockPath())
	if err := holder.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { _ = holder.Wait(); close(done) }()
	for deadline := time.Now().Add(10 * time.Second); !holdsLock(m); time.Sleep(50 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the holder never took the lock")
		}
	}
	stop = func() { _ = holder.Process.Kill(); <-done }
	t.Cleanup(stop)
	return stop
}

// A helper killed with SIGKILL leaves its pidfile, and a helper started
// again by hand takes the lock before it replaces it. With the lock held
// and no helper of the launch file running, a bystander of the stale pid
// - "daemon" in its command line - and its children are nobody the
// teardown may touch: Down refuses, says why and keeps the sandbox, and
// works once the hand-started helper stopped.
func TestStalePidfileIsNoEvidence(t *testing.T) {
	p := makeSandbox(t)
	by := exec.Command("/bin/sh", "-c", "sleep 60; :", "daemon")
	if err := by.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = by.Process.Kill(); _ = by.Wait() }()
	if err := os.WriteFile(p.m.pidPath(), []byte(strconv.Itoa(by.Process.Pid)), 0o600); err != nil {
		t.Fatal(err)
	}
	var child procRow
	for deadline := time.Now().Add(5 * time.Second); child.pid == 0 && time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		table, _ := procTable()
		for _, row := range table {
			if row.ppid == by.Process.Pid {
				child = row
			}
		}
	}
	if child.pid == 0 {
		t.Fatal("the bystander's child never showed")
	}
	stop := holdLock(t, &p.m)
	if rows := daemonRows(&p.m); len(rows) != 0 {
		t.Errorf("the pidfile named helper rows %v", rows)
	}
	err := Down(context.Background(), p.root, nil)
	if err == nil || !strings.Contains(err.Error(), "started by hand") || !strings.Contains(err.Error(), p.m.lockPath()) {
		t.Errorf("Down with a hand-started helper: %v", err)
	}
	if _, err := os.Lstat(p.m.markerPath()); err != nil {
		t.Fatalf("Down removed the sandbox: %v", err)
	}
	if !signalIfSame(child, 0) {
		t.Error("the teardown reached the bystander's child")
	}
	stop()
	if err := Down(context.Background(), p.root, nil); err != nil {
		t.Fatalf("Down once the hand-started helper stopped: %v", err)
	}
	if !signalIfSame(child, 0) {
		t.Error("the teardown reached the bystander's child")
	}
}

// A launch step of another run - the same path made again by a later up
// - is refused before it writes anything.
func TestLaunchRefusesAnotherRun(t *testing.T) {
	p := makeSandbox(t)
	other, err := newRun()
	if err != nil {
		t.Fatal(err)
	}
	if err := Launch(p.root, other, "/bin/false"); err == nil {
		t.Fatal("a launch of another run went ahead")
	}
	if _, err := os.Lstat(p.m.launchPath()); !os.IsNotExist(err) {
		t.Error("a refused launch wrote the launch file")
	}
	if err := DownRun(context.Background(), p.root, other, nil); err == nil {
		t.Error("DownRun took down another run's sandbox")
	}
	if err := callOff(&p.m); err != nil {
		t.Fatal(err)
	}
	if err := Launch(p.root, p.m.Run, "/bin/false"); err != errCalledOff {
		t.Errorf("a called-off launch answered %v", err)
	}
}

// Start times come from ps in UTC and are read in UTC, whatever zone the
// caller runs in.
func TestStartTimesDoNotDependOnTheZone(t *testing.T) {
	saved := time.Local
	time.Local = time.FixedZone("far", 14*3600-1800)
	defer func() { time.Local = saved }()
	table, err := procTable()
	if err != nil {
		t.Fatal(err)
	}
	row, ok := table[os.Getpid()]
	if !ok {
		t.Fatal("this process is not in the table")
	}
	if d := time.Since(row.started); d < -time.Minute || d > time.Hour {
		t.Errorf("this process started %v ago by the table", d)
	}
}
