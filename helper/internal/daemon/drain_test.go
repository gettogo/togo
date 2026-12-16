package daemon

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/rpc"
	"github.com/gettogo/togo/helper/internal/sockd"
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
