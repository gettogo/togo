package daemon

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/rpc"
	"github.com/gettogo/togo/helper/internal/session"
	"github.com/gettogo/togo/helper/internal/sockd"
	"github.com/gettogo/togo/helper/internal/wire"
)

// hangingOpenCode writes an opencode whose version command never returns
// and returns a check that it was asked.
func hangingOpenCode(t *testing.T, env *restartEnv) (asked func() bool) {
	t.Helper()
	prog := filepath.Join(env.bin, "opencode")
	script := "#!/bin/sh\nif [ \"$1\" = --version ]; then echo asked > \"$0.probe\"; exec /bin/sleep 300; fi\nread -r line\n"
	if err := os.WriteFile(prog, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return func() bool { _, err := os.Stat(prog + ".probe"); return err == nil }
}

// A client's session.create waits for the agent's version command. Both
// ways the helper is asked to stop end that wait, and the request makes no
// session: one started then would have no endpoint for good.
func TestStopEndsALaunchAClientWaitsFor(t *testing.T) {
	for _, route := range []string{"signal", "local.shutdown"} {
		t.Run(route, func(t *testing.T) {
			env := newRestartEnv(t)
			t.Setenv("TOGO_HOME", env.togoHome)
			asked := hangingOpenCode(t, env)
			c := env.daemon(t)
			finish := c.Start(t.Context())
			home, d := shortHome(t), New()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			stopped := make(chan struct{})
			go func() {
				defer close(stopped)
				_ = Run(ctx, Config{Home: home, Daemon: d, Info: testInfo, Logf: t.Logf,
					Build:     func(context.Context) (rpc.Handler, error) { return c.Handler(), nil },
					Interrupt: c.Harness.StopLaunches,
					Finish:    func() { finish(nil) }})
			}()
			t.Cleanup(func() { cancel(); <-stopped })
			// The socket's file is there before the helper listens on it,
			// so the wait is for a connection, not for the file.
			var conn net.Conn
			waitFor(t, func() bool {
				var err error
				conn, err = sockd.Dial(t.Context(), SocketPath(home))
				return err == nil
			})
			defer conn.Close()
			for _, frame := range []string{string(helloFrame),
				`{"jsonrpc":"2.0","id":2,"method":"session.create","params":{"agent":"opencode","cwd":"` + env.home + `/proj"}}`} {
				if err := rpc.WriteFrame(conn, []byte(frame)); err != nil {
					t.Fatal(err)
				}
			}
			waitFor(t, asked)
			if route == "signal" {
				cancel()
			} else {
				requestShutdown(t, home)
			}
			select {
			case <-stopped:
			case <-time.After(2 * time.Second):
				t.Fatal("the stop waits for the client's launch")
			}
			list, err := c.API.Sessions.List(t.Context())
			if err != nil || len(list) != 0 {
				t.Fatalf("the interrupted request left %d sessions (%v)", len(list), err)
			}
		})
	}
}

// The hub's word of a session whose version command hangs holds up nothing
// else the hub publishes: an approval is opened and answered meanwhile.
func TestAnApprovalIsAnsweredWhileAVersionCommandHangs(t *testing.T) {
	env := newRestartEnv(t)
	t.Setenv("TOGO_HOME", env.togoHome)
	asked := hangingOpenCode(t, env)
	c := env.daemon(t)
	args, vars := session.EndpointArgs, session.EndpointEnv
	session.EndpointArgs, session.EndpointEnv = nil, nil
	t.Cleanup(func() { session.EndpointArgs, session.EndpointEnv = args, vars })
	s, err := c.API.Sessions.Create(t.Context(), session.CreateOpts{Agent: "opencode", Cwd: "~/proj", Muted: true})
	if err != nil {
		t.Fatal(err)
	}
	announced := make(chan struct{})
	go func() { defer close(announced); c.Hub.PublishSession(s) }()
	t.Cleanup(func() { c.Harness.Stop(); <-announced; c.Harness.Unload(s.ID) })
	waitFor(t, asked)
	answered := make(chan error, 1)
	go func() {
		a, _ := c.Approvals.OpenAsk(t.Context(), wire.AskParams{Title: "Go on?", Options: []string{"Yes", "No"}})
		answered <- c.Approvals.Answer(t.Context(), a.RequestID, "approve", wire.ResolutionPhone)
	}()
	select {
	case err := <-answered:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the answer waits for the version command")
	}
}
