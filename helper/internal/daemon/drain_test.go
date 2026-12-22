package daemon

import (
	"context"
	"errors"
	"net"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gettogo/togo/helper/internal/rpc"
	"github.com/gettogo/togo/helper/internal/sockd"
	"github.com/gettogo/togo/helper/internal/wire"
)

// Drain runs after the daemon stops accepting and before it closes the
// connections it serves, so what it still owes them can reach them.
func TestDrainRunsWhileConnectionsAreStillOpen(t *testing.T) {
	home := shortHome(t)
	ctx, cancel := context.WithCancel(context.Background())
	drained := make(chan bool, 1)
	var c net.Conn
	done := make(chan error, 1)
	go func() {
		done <- Run(ctx, Config{Home: home, Build: buildPing, Info: testInfo, Logf: t.Logf, Drain: func() {
			// The served connection is still open: a read waits rather
			// than ending.
			c.SetReadDeadline(time.Now().Add(50 * time.Millisecond))
			_, err := c.Read(make([]byte, 1))
			var ne net.Error
			drained <- errors.As(err, &ne) && ne.Timeout()
		}})
	}()
	deadline := time.Now().Add(10 * time.Second)
	for {
		conn, err := sockd.Dial(context.Background(), SocketPath(home))
		if err == nil {
			c = conn
			break
		}
		if time.Now().After(deadline) {
			t.Fatal(err)
		}
		time.Sleep(20 * time.Millisecond)
	}
	defer c.Close()
	if err := rpc.WriteFrame(c, []byte(helloRequest)); err != nil {
		t.Fatal(err)
	}
	if _, err := rpc.ReadFrame(c); err != nil {
		t.Fatal(err)
	}
	cancel()
	select {
	case ok := <-drained:
		if !ok {
			t.Error("the connection was closed before Drain")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Drain never ran")
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	c.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := c.Read(make([]byte, 1)); err == nil {
		t.Error("the connection outlived Run")
	}
}

// An idle listener lets synctest wait until the accept loop has had
// every chance to run, even while Drain is deliberately held.
type idleListener struct {
	closed chan struct{}
	err    error
}

func (l *idleListener) Accept() (net.Conn, error) {
	if l.err != nil {
		return nil, l.err
	}
	<-l.closed
	return nil, net.ErrClosed
}

func (l *idleListener) Close() error {
	close(l.closed)
	return nil
}

func (*idleListener) Addr() net.Addr { return &net.UnixAddr{} }

func TestDrainBeforeFinishWithoutConnections(t *testing.T) {
	for _, reason := range []string{"cancel", "restart", "build error", "accept error"} {
		t.Run(reason, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				ln := &idleListener{closed: make(chan struct{})}
				release := make(chan struct{})
				steps := make(chan string, 8)
				done := make(chan error, 1)
				cfg := Config{Build: buildPing, Daemon: New(),
					Drain: func() {
						steps <- "drain"
						<-release
					},
					Interrupt: func() { steps <- "interrupt" },
					Finish:    func() { steps <- "finish" },
				}
				var want error
				switch reason {
				case "build error":
					want = errors.New("build failed")
					cfg.Build = func(context.Context) (rpc.Handler, error) { return nil, want }
				case "accept error":
					want = errors.New("accept failed")
					ln.err = want
				case "restart":
					want = ErrShutdown
				}
				go func() { done <- runListener(ctx, cfg, ln) }()
				synctest.Wait()
				switch reason {
				case "cancel":
					cancel()
				case "restart":
					cfg.Daemon.Shutdown(wire.ShutdownIdle)
					<-cfg.Daemon.Exit()
				}
				synctest.Wait()
				select {
				case <-ln.closed:
				default:
					t.Error("listener still open")
				}
				if len(steps) != 1 || <-steps != "drain" {
					t.Error("Drain must run alone before Interrupt and Finish, even with no clients")
				}
				close(release)
				if err := <-done; !errors.Is(err, want) {
					t.Errorf("runListener = %v, want %v", err, want)
				}
				synctest.Wait()
				if len(steps) != 2 || <-steps != "interrupt" || <-steps != "finish" {
					t.Error("want Interrupt then Finish exactly once after Drain")
				}
			})
		})
	}
}
