package engine

import (
	"bytes"
	"context"
	"errors"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/source"
	"github.com/gettogo/togo/helper/internal/session"
)

// A hook command has its answer after a few seconds, or at once when the
// helper stops, while the session's look-ups may still run. A drain that
// begins then waits for the hook, and the hook is stored once it says so.
func TestDrainWaitsForAHookWhoseSessionIsStillBuilt(t *testing.T) {
	for name, id := range map[string]string{"answered in time": "s_slowbuild1", "answered at a stop": "s_slowbuild2"} {
		t.Run(name, func(t *testing.T) {
			home, togoHome := t.TempDir(), t.TempDir()
			var notes atomic.Int32
			cfg := storeEngine(t, home, togoHome, &notes, id).cfg
			release := make(chan struct{})
			cfg.LaunchFile = func(string) string { <-release; return "" }
			e := New(cfg)
			t.Cleanup(func() { e.Forget(id) })
			deliver(id, turnRecord(1, harness.StateOK))
			if name == "answered at a stop" {
				time.AfterFunc(50*time.Millisecond, e.StopLaunches)
			}
			start := time.Now()
			e.Delivered(id) // the hook is acknowledged
			if took := time.Since(start); name == "answered at a stop" && took > stopLimit {
				t.Errorf("the hook command held the stop for %v", took)
			}
			drained := make(chan bool, 1)
			go func() { drained <- source.Hooks.Drain(id, 20*time.Second) }()
			select {
			case ok := <-drained:
				close(release)
				t.Fatalf("drained (%v) with an accepted hook unread", ok)
			case <-time.After(200 * time.Millisecond):
			}
			close(release)
			if !<-drained {
				t.Fatal("the accepted hook was not read")
			}
			raw, err := os.ReadFile(hookStorePath(togoHome, id, 1))
			if err != nil || bytes.Count(raw, []byte("\n"))-1 != 1 {
				t.Fatalf("the accepted hook is not stored (%v):\n%s", err, raw)
			}
		})
	}
}

// A hook for a session that does not exist holds up no drain.
func TestDrainDoesNotWaitForAHookOfNoSession(t *testing.T) {
	const id = "s_nosuchone1"
	e := New(Config{TogoHome: t.TempDir(), Sessions: fakeSessions{}})
	t.Cleanup(func() { e.Forget(id) })
	deliver(id, turnRecord(1, harness.StateOK))
	e.Delivered(id)
	if !source.Hooks.Drain(id, 0) {
		t.Fatal("a stray hook holds up the drain")
	}
}

// An endpoint can be restored on any of the looks a session's start takes,
// the first having failed for a moment. The session then talks to it: its
// environment names the endpoint its adapter was taken from.
func TestASessionUsesAnEndpointRestoredOnALaterLook(t *testing.T) {
	const id = "s_abcdefghij"
	for name, failures := range map[string]int32{"the second look": 1, "the version check's look": 2} {
		t.Run(name, func(t *testing.T) {
			e := fakeServerEngine(t, "serve")
			argv := []string{"fakesrv", "--resume", "another-conversation"}
			e.noteRelaunch(id, argv)
			if e.EndpointArgs("fakesrv", id, "") == nil {
				t.Fatal("server did not start")
			}
			t.Cleanup(func() { e.Forget(id) })
			info := session.Session{ID: id, Agent: "fakesrv", Managed: true, Command: []string{"fakesrv"}}
			var looks atomic.Int32
			cfg := e.cfg
			cfg.Sessions = recoverySessions(func(context.Context, string) (session.Session, error) {
				if looks.Add(1) <= failures {
					return session.Session{}, errors.New("the list could not be read")
				}
				return info, nil
			})
			next := New(cfg)
			t.Cleanup(next.Stop)
			s := next.track(info)
			if s == nil || s.ad == nil {
				t.Fatal("the session is not served")
			}
			s.begin()
			<-s.ready
			ep, ok := next.endpointFor(t.Context(), id)
			if !ok {
				t.Fatal("the endpoint was not restored")
			}
			s.mu.Lock()
			env := s.env
			s.mu.Unlock()
			if env.Endpoint != ep.url() || env.Auth != ep.auth() || env.Vars["socket"] != ep.socket {
				t.Fatalf("the session talks to %q (socket %q), want %q", env.Endpoint, env.Vars["socket"], ep.url())
			}
			if len(env.Argv) != len(argv) {
				t.Fatalf("the session reads argv %v, want %v", env.Argv, argv)
			}
		})
	}
}
