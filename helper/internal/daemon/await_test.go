package daemon

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/rpc"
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

	// A daemon that answers ends that wait: the next restart has its own.
	ctx, stop := context.WithCancel(context.Background())
	ran := make(chan error, 1)
	go func() { ran <- Run(ctx, Config{Home: home, Build: buildPing, Info: testInfo}) }()
	c, _, err := Await(context.Background(), home, service, 30*time.Second)
	if err != nil {
		t.Fatalf("Await with a daemon = %v", err)
	}
	c.Close()
	stop()
	<-ran
	fullWait(t, home, service)
}

// fullWait checks that a serve waits for the whole of a new wait.
func fullWait(t *testing.T, home string, start func(context.Context) (Started, error)) {
	t.Helper()
	begin := time.Now()
	if _, _, err := Await(context.Background(), home, start, 4*time.Second); !errors.Is(err, ErrNotBack) {
		t.Fatalf("Await = %v, want ErrNotBack", err)
	}
	if waited := time.Since(begin); waited < 4*time.Second {
		t.Errorf("waited %v, want the full wait", waited)
	}
}

// Each daemon the service starts listens and ends before it answers
// anyone. That is no return, so the wait goes on from where it was.
func TestAwaitContinuesWhileDaemonsOnlyListen(t *testing.T) {
	home := shortHome(t)
	var runs atomic.Int32
	service := func(ctx context.Context) (Started, error) {
		runs.Add(1)
		_ = Run(ctx, Config{Home: home, Info: testInfo, Build: func(context.Context) (rpc.Handler, error) {
			return nil, errors.New("broken state")
		}})
		return Started{Service: true}, nil
	}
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
	if runs.Load() < 2 {
		t.Errorf("the daemon ran %d times, want a loop", runs.Load())
	}
}

// Each daemon the service starts answers hello while it is being built, and
// then fails. No client gets that connection, and the wait goes on, so the
// next one reaches the terminal in time.
func TestAwaitContinuesWhileBuildsFailAfterHello(t *testing.T) {
	home := shortHome(t)
	ctx, cancel := context.WithCancel(context.Background())
	var (
		runs, greeted atomic.Int32
		daemons       sync.WaitGroup
	)
	defer daemons.Wait()
	defer cancel()
	service := func(context.Context) (Started, error) {
		daemons.Go(func() {
			_ = Run(ctx, Config{Home: home, Info: testInfo, Build: func(context.Context) (rpc.Handler, error) {
				runs.Add(1)
				if _, err := probe(ctx, SocketPath(home)); err == nil {
					greeted.Add(1)
				}
				time.Sleep(time.Second)
				return nil, errors.New("broken state")
			}})
		})
		return Started{Service: true}, nil
	}
	const wait = 8 * time.Second
	first, stop := context.WithTimeout(context.Background(), 5*time.Second)
	defer stop()
	if c, _, err := Await(first, home, service, wait); !errors.Is(err, context.DeadlineExceeded) {
		if c != nil {
			c.Close()
		}
		t.Fatalf("first Await = %v, want its context's end", err)
	}
	begin := time.Now()
	c, _, err := Await(context.Background(), home, service, wait)
	if !errors.Is(err, ErrNotBack) {
		if c != nil {
			c.Close()
		}
		t.Fatalf("second Await = %v, want ErrNotBack", err)
	}
	if waited := time.Since(begin); waited > 5*time.Second {
		t.Errorf("the second serve waited %v, want what was left of the first's wait", waited)
	}
	if runs.Load() < 2 || greeted.Load() != runs.Load() {
		t.Errorf("%d daemons ran and %d answered hello, want a loop in which all did", runs.Load(), greeted.Load())
	}
}

// serving counts the connections daemons of this process serve and the
// calls they hold until they are built.
func serving() (conns, held int) {
	buf := make([]byte, 4<<20)
	stacks := string(buf[:runtime.Stack(buf, true)])
	return strings.Count(stacks, "/internal/rpc.Serve("), strings.Count(stacks, ".(*pendingHandler).Handle(")
}

// Clients give up on a daemon that does not finish building. What they
// asked it goes with them: nothing piles up in it, whatever its version (a
// daemon notices a client that left only during calls it runs concurrently).
func TestAwaitLeavesNothingInADaemonBeingBuilt(t *testing.T) {
	home := shortHome(t)
	info := testInfo
	info.Concurrent = Concurrent
	gate := make(chan struct{})
	ctx, cancel := context.WithCancel(context.Background())
	ran := make(chan error, 1)
	go func() {
		ran <- Run(ctx, Config{Home: home, Info: info, Build: func(context.Context) (rpc.Handler, error) {
			<-gate
			return pingHandler{}, nil
		}})
	}()
	defer func() { close(gate); cancel(); <-ran }()
	service := func(context.Context) (Started, error) { return Started{Service: true}, nil }
	most := make(chan int, 1)
	time.AfterFunc(700*time.Millisecond, func() { _, held := serving(); most <- held })
	for range 3 {
		if _, _, err := Await(context.Background(), home, service, time.Second); !errors.Is(err, ErrNotBack) {
			t.Fatalf("Await = %v, want ErrNotBack", err)
		}
	}
	if n := <-most; n != 1 {
		t.Errorf("one serve held %d calls in the daemon, want 1", n)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		conns, held := serving()
		if conns == 0 && held == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d connections and %d calls are left in the daemon after every client went", conns, held)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// A daemon gets built after the last client gave up on it. That ends the
// outage although no serve is there to see it: a restart later on has a
// wait of its own.
func TestAwaitHasItsOwnWaitAfterADaemonCameBackUnseen(t *testing.T) {
	home := shortHome(t)
	service := func(context.Context) (Started, error) { return Started{Service: true}, nil }
	gate := make(chan struct{})
	finishing := make(chan struct{})
	ctx, cancel := context.WithCancel(context.Background())
	ran := make(chan error, 1)
	go func() {
		ran <- Run(ctx, Config{Home: home, Info: testInfo,
			Build:  func(context.Context) (rpc.Handler, error) { <-gate; return pingHandler{}, nil },
			Finish: func() { close(finishing); time.Sleep(4 * time.Second) }})
	}()
	if _, _, err := Await(context.Background(), home, service, time.Second); !errors.Is(err, ErrNotBack) {
		t.Fatalf("Await = %v, want ErrNotBack", err)
	}
	// The outage began a minute before the restart below.
	began := time.Now().Add(-time.Minute)
	if err := os.Chtimes(waitPath(home), began, began); err != nil {
		t.Fatal(err)
	}
	close(gate)
	bounded, stop := context.WithTimeout(context.Background(), 30*time.Second)
	defer stop()
	if err := built(bounded, home); err != nil {
		t.Fatalf("the daemon was not built: %v", err)
	}

	cancel()
	<-finishing
	next, end := context.WithCancel(context.Background())
	ranNext := make(chan error, 1)
	c, _, err := Await(context.Background(), home, func(context.Context) (Started, error) {
		go func() { ranNext <- Run(next, Config{Home: home, Build: buildPing, Info: testInfo}) }()
		return Started{Service: true}, nil
	}, 15*time.Second)
	<-ran
	if err != nil {
		end()
		t.Fatalf("Await during the next restart = %v, want the new daemon", err)
	}
	c.Close()
	end()
	<-ranNext
}

// A daemon that takes a while to build is waited for, and then has ended
// the outage.
func TestAwaitWaitsForASlowBuild(t *testing.T) {
	home := shortHome(t)
	ctx, cancel := context.WithCancel(context.Background())
	ran := make(chan error, 1)
	var ready atomic.Bool
	c, _, err := Await(context.Background(), home, func(context.Context) (Started, error) {
		go func() {
			ran <- Run(ctx, Config{Home: home, Info: testInfo, Build: func(context.Context) (rpc.Handler, error) {
				time.Sleep(time.Second)
				ready.Store(true)
				return pingHandler{}, nil
			}})
		}()
		return Started{Service: true}, nil
	}, 30*time.Second)
	if err != nil {
		t.Fatalf("Await = %v, want the daemon", err)
	}
	c.Close()
	if !ready.Load() {
		t.Error("connected before the daemon was built")
	}
	if _, err := os.Stat(waitPath(home)); !os.IsNotExist(err) {
		t.Errorf("the wait goes on after the daemon was built: %v", err)
	}
	cancel()
	<-ran
}

// Nobody connected after an earlier outage, so its file is still there.
// A restart much later is not part of it.
func TestAwaitIgnoresTheWaitOfAnOldOutage(t *testing.T) {
	home := shortHome(t)
	path := filepath.Join(home, "run", "serve-wait")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	fullWait(t, home, func(context.Context) (Started, error) { return Started{Service: true}, nil })
}

// The wait cannot be shared where run/ cannot be written. It then ends
// well within the 10 s the app gives one connection.
func TestAwaitIsShortWhenTheWaitCannotBeShared(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root writes to a read-only directory")
	}
	home := shortHome(t)
	release, err := sockd.Lock(LockPath(home))
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if err := os.WriteFile(PIDPath(home), []byte("1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	run := filepath.Dir(PIDPath(home))
	if err := os.Chmod(run, 0o500); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(run, 0o700)
	begin := time.Now()
	_, _, err = Await(context.Background(), home, func(context.Context) (Started, error) {
		t.Error("started a daemon while one holds the lock")
		return Started{}, nil
	}, ServeWait)
	if !errors.Is(err, ErrNotBack) {
		t.Fatalf("Await = %v, want ErrNotBack", err)
	}
	if waited := time.Since(begin); waited > 8*time.Second {
		t.Errorf("waited %v, longer than a client's connection lasts", waited)
	}
}

// answerHello listens on home's socket and hands every connection to
// answer, then closes it. stop ends the listener.
func answerHello(t *testing.T, home string, answer func(net.Conn)) (conns *atomic.Int32, stop func()) {
	t.Helper()
	ln, err := sockd.Listen(SocketPath(home))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	conns = new(atomic.Int32)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			conns.Add(1)
			go func() {
				defer c.Close()
				answer(c)
			}()
		}
	}()
	return conns, func() { ln.Close() }
}

// A daemon that answers hello with an error is there and stays: waiting
// changes nothing.
func TestAwaitEndsWhenTheDaemonRefusesHello(t *testing.T) {
	home := shortHome(t)
	conns, _ := answerHello(t, home, func(c net.Conn) {
		if _, err := rpc.ReadFrame(c); err == nil {
			_ = rpc.WriteFrame(c, []byte(`{"jsonrpc":"2.0","id":1,"error":{"code":-32603,"message":"internal error"}}`))
		}
	})
	_, _, err := Await(context.Background(), home, func(context.Context) (Started, error) {
		t.Error("started a daemon beside one that answers")
		return Started{Service: true}, nil
	}, 3*time.Second)
	if !errors.Is(err, ErrUnresponsive) {
		t.Fatalf("Await = %v, want ErrUnresponsive", err)
	}
	if n := conns.Load(); n > 2 {
		t.Errorf("%d connections, want one hello", n)
	}
}

// One that hangs up in the middle of its answer is going away: the next
// one is waited for.
func TestAwaitWaitsWhenHelloIsCutShort(t *testing.T) {
	home := shortHome(t)
	_, stopOld := answerHello(t, home, func(c net.Conn) {
		if _, err := rpc.ReadFrame(c); err == nil {
			_, _ = c.Write([]byte{0, 0, 1, 0, '{'})
		}
	})
	ctx, cancel := context.WithCancel(context.Background())
	ran := make(chan error, 1)
	time.AfterFunc(500*time.Millisecond, func() {
		stopOld()
		ran <- Run(ctx, Config{Home: home, Build: buildPing, Info: testInfo})
	})
	c, _, err := Await(context.Background(), home, func(context.Context) (Started, error) {
		return Started{Service: true}, nil
	}, 30*time.Second)
	if err != nil {
		t.Fatalf("Await = %v, want the next daemon", err)
	}
	c.Close()
	cancel()
	<-ran
}

// The wait covers a daemon's way out (2 s for the workspace streams, then
// the exit steps) and the start of the next one.
func TestServeWaitCoversTheExitSteps(t *testing.T) {
	exit := 2*time.Second + exitHookWait + exitServiceWait + exitFlushWait
	if ServeWait < exit+StartWait {
		t.Errorf("ServeWait %v leaves too little after %v on the way out", ServeWait, exit)
	}
}
