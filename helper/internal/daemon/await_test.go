package daemon

import (
	"context"
	"errors"
	"os"
	"path/filepath"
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

// The app gives up on a connection that does not answer its hello in 10 s
// and opens another. The wait is one for all of them, so the later one is
// answered in time.
func TestAwaitContinuesTheWaitOfAnEarlierServe(t *testing.T) {
	home := shortHome(t)
	service := func(context.Context) (Started, error) { return Started{Service: true}, nil }
	const wait = 8 * time.Second
	first, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, _, err := Await(first, home, service, wait); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("first Await = %v, want its context's end", err)
	}
	begin := time.Now()
	if _, _, err := Await(context.Background(), home, service, wait); !errors.Is(err, ErrNotBack) {
		t.Fatalf("second Await = %v, want ErrNotBack", err)
	}
	if waited := time.Since(begin); waited > 5*time.Second {
		t.Errorf("the second serve waited %v, want what was left of the first's wait", waited)
	}

	// A daemon that comes up ends that wait: the next restart has its own.
	ctx, stop := context.WithCancel(context.Background())
	ran := make(chan error, 1)
	go func() { ran <- Run(ctx, Config{Home: home, Build: buildPing, Info: testInfo}) }()
	deadline := time.Now().Add(30 * time.Second)
	for {
		if c, err := sockd.Dial(context.Background(), SocketPath(home)); err == nil {
			c.Close()
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("daemon did not start")
		}
		time.Sleep(10 * time.Millisecond)
	}
	stop()
	<-ran
	begin = time.Now()
	if _, _, err := Await(context.Background(), home, service, 4*time.Second); !errors.Is(err, ErrNotBack) {
		t.Fatalf("Await after a daemon ran = %v, want ErrNotBack", err)
	}
	if waited := time.Since(begin); waited < 4*time.Second {
		t.Errorf("waited %v after a daemon ran, want the full wait", waited)
	}
}

// The wait covers a daemon's way out (2 s for the workspace streams, then
// the exit steps) and the start of the next one.
func TestServeWaitCoversTheExitSteps(t *testing.T) {
	exit := 2*time.Second + exitHookWait + exitServiceWait + exitFlushWait
	if ServeWait < exit+StartWait {
		t.Errorf("ServeWait %v leaves too little after %v on the way out", ServeWait, exit)
	}
}
