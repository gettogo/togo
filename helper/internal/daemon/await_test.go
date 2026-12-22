package daemon

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/sockd"
)

// A service owns the daemon and it keeps crashing: the wait ends at its
// bound, and the manager is not asked at every look.
func TestAwaitIsBoundedWhileAServiceCrashes(t *testing.T) {
	var asked atomic.Int32
	_, _, err := Await(context.Background(), shortHome(t), func(context.Context) (Started, error) {
		asked.Add(1)
		return Started{Service: true}, nil
	}, 3*time.Second)
	if !errors.Is(err, ErrNotBack) {
		t.Fatalf("Await = %v, want ErrNotBack", err)
	}
	if n := asked.Load(); n < 1 || n > 2 {
		t.Errorf("asked the service %d times in 3 s, want 1 or 2", n)
	}
}

// A daemon started directly that ends at once, with status 0 because
// another one holds the lock: that one is waited for.
func TestAwaitFollowsTheDaemonThatWonTheLock(t *testing.T) {
	home := shortHome(t)
	ctx, cancel := context.WithCancel(context.Background())
	ran := make(chan error, 1)
	c, _, err := Await(context.Background(), home, func(context.Context) (Started, error) {
		exited := make(chan error, 1)
		exited <- nil
		time.AfterFunc(500*time.Millisecond, func() {
			ran <- Run(ctx, Config{Home: home, Build: buildPing, Info: testInfo})
		})
		return Started{PID: 1, Exited: exited}, nil
	}, 30*time.Second)
	if err != nil {
		t.Fatalf("Await = %v, want the other daemon", err)
	}
	c.Close()
	cancel()
	<-ran
}

// A daemon that takes the lock and ends before it listens can not run
// here, even when it was seen with the lock.
func TestAwaitReportsADaemonThatCannotListen(t *testing.T) {
	home := shortHome(t)
	_, _, err := Await(context.Background(), home, func(context.Context) (Started, error) {
		release, err := sockd.Lock(LockPath(home))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(PIDPath(home), []byte("1\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		exited := make(chan error, 1)
		time.AfterFunc(300*time.Millisecond, func() {
			os.Remove(PIDPath(home))
			release()
			exited <- errors.New("exit status 1")
		})
		return Started{PID: 1, Exited: exited}, nil
	}, 30*time.Second)
	if !errors.Is(err, ErrNoDaemon) {
		t.Fatalf("Await = %v, want ErrNoDaemon", err)
	}
}

// A pid file left by a crash can name a process that runs now for another
// reason. The free lock tells that no daemon is there.
func TestAwaitIgnoresALeftoverPIDFile(t *testing.T) {
	home := shortHome(t)
	if err := os.MkdirAll(filepath.Dir(PIDPath(home)), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(PIDPath(home), []byte("1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, _, err := Await(context.Background(), home, func(context.Context) (Started, error) {
		return Started{}, errors.New("no binary")
	}, 30*time.Second)
	if !errors.Is(err, ErrNoDaemon) {
		t.Fatalf("Await = %v, want ErrNoDaemon", err)
	}
}

// The wait covers a daemon's way out with room to start the next one.
func TestServeWaitCoversTheExitSteps(t *testing.T) {
	if exit := exitHookWait + exitServiceWait + exitFlushWait; ServeWait < exit+10*time.Second {
		t.Errorf("ServeWait %v leaves too little after %v of exit steps", ServeWait, exit)
	}
	if strings.Contains(ErrNotBack.Error(), "\n") {
		t.Error("the message for stderr is more than one line")
	}
}
