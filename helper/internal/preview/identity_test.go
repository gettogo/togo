package preview

import (
	"context"
	"os"
	"os/exec"
	"strconv"
	"syscall"
	"testing"
	"time"
)

// A helper killed with SIGKILL leaves its pidfile; with the lock free a
// later process of that pid - here a bystander with "daemon" in its
// command line - is nobody the teardown may touch, nor its children.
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
	var child int
	for deadline := time.Now().Add(5 * time.Second); child == 0 && time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		table, _ := procTable()
		for _, row := range table {
			if row.ppid == by.Process.Pid {
				child = row.pid
			}
		}
	}
	if child == 0 {
		t.Fatal("the bystander's child never showed")
	}
	if rows := daemonRows(&p.m); len(rows) != 0 {
		t.Errorf("a stale pidfile names helper rows %v", rows)
	}
	if err := Down(context.Background(), p.root, nil); err != nil {
		t.Fatal(err)
	}
	for _, pid := range []int{by.Process.Pid, child} {
		if syscall.Kill(pid, 0) != nil {
			t.Errorf("the teardown killed bystander pid %d", pid)
		}
	}
}

// TestLockHolderProcess is not a test: it is the process the next test
// starts to hold a sandbox's lock, as a helper started again by hand would.
func TestLockHolderProcess(t *testing.T) {
	lock := os.Getenv("PREVIEW_TEST_HOLD_LOCK")
	if lock == "" {
		t.Skip("only run as a child of TestHandStartedHelperIsStoppedByPid")
	}
	f, err := os.OpenFile(lock, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		os.Exit(3)
	}
	if unixFlockNB(f.Fd()) != nil {
		os.Exit(4)
	}
	select {}
}

// A helper started again by hand with the contract's environment sits in
// a process group it does not lead: the teardown must stop it by its pid,
// never signal the group (here: this test's own).
func TestHandStartedHelperIsStoppedByPid(t *testing.T) {
	p := makeSandbox(t)
	holder := exec.Command(os.Args[0], "-test.run=^TestLockHolderProcess$", "--", "daemon")
	holder.Env = append(os.Environ(), "PREVIEW_TEST_HOLD_LOCK="+p.m.lockPath())
	if err := holder.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { _ = holder.Wait(); close(done) }()
	defer func() { _ = holder.Process.Kill(); <-done }()
	if err := os.WriteFile(p.m.pidPath(), []byte(strconv.Itoa(holder.Process.Pid)), 0o600); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(10 * time.Second); !holdsLock(&p.m); time.Sleep(50 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the holder never took the lock")
		}
	}
	if pgid, _ := syscall.Getpgid(holder.Process.Pid); pgid == holder.Process.Pid {
		t.Fatal("the holder leads its own group; the test needs an inherited one")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	if err := Down(ctx, p.root, nil); err != nil {
		t.Fatalf("Down: %v", err)
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Error("the hand-started helper still runs")
	}
	if _, err := os.Lstat(p.root); !os.IsNotExist(err) {
		t.Error("the sandbox stayed")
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
