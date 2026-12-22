package engine

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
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
	for name, failures := range map[string]int32{"the second look": 1, "the last look of the build": 2, "the version check's look": 3} {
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

// A hook asks for its session while the hub's word of the same session
// arrives. The hook's own look-up then fails for a moment: the session is
// being built all the same, and a drain waits for the hook.
func TestDrainWaitsForAHookWhoseLookUpFailedBesideABuild(t *testing.T) {
	const id = "s_lookfails1"
	home, togoHome := t.TempDir(), t.TempDir()
	var notes atomic.Int32
	cfg := storeEngine(t, home, togoHome, &notes, id).cfg
	info, err := cfg.Sessions.Resolve(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	looking, fail, release := make(chan struct{}, 8), make(chan struct{}), make(chan struct{})
	cfg.Sessions = recoverySessions(func(context.Context, string) (session.Session, error) {
		looking <- struct{}{}
		<-fail
		return session.Session{}, errors.New("the list could not be read")
	})
	cfg.LaunchFile = func(string) string { <-release; return "" }
	e := New(cfg)
	t.Cleanup(func() { e.Forget(id) })
	deliver(id, turnRecord(1, harness.StateOK))
	acknowledged := make(chan struct{})
	go func() { defer close(acknowledged); e.Delivered(id) }()
	within(t, "reaching the look-up", looking)
	e.Observe(sessionEvent(info))
	close(fail)
	select {
	case <-acknowledged:
	case <-time.After(200 * time.Millisecond):
		e.StopLaunches()
		within(t, "acknowledging the hook", acknowledged)
	}
	early := source.Hooks.Drain(id, 0)
	close(release)
	if early {
		t.Fatal("drained with an accepted hook unread")
	}
	if !source.Hooks.Drain(id, 20*time.Second) {
		t.Fatal("the accepted hook was not read")
	}
	raw, err := os.ReadFile(hookStorePath(togoHome, id, 1))
	if err != nil || bytes.Count(raw, []byte("\n"))-1 != 1 {
		t.Fatalf("the accepted hook is not stored (%v):\n%s", err, raw)
	}
}

// The agent runs on while its program is upgraded to a version another
// adapter serves. Its endpoint, restored on the last look, decides the
// adapter, not the program now installed.
func TestARunningAgentKeepsItsAdapterAfterAnUpgrade(t *testing.T) {
	const id = "s_abcdefghij"
	e := fakeServerEngine(t, "serve")
	cfg := e.cfg
	cfg.AdapterDir = t.TempDir()
	for adapter, rng := range map[string]string{"fakecliv1": ">=1.0.0 <2", "fakecliv2": ">=2.0.0 <3"} {
		text := `adapter: ` + adapter + `
name: Fake CLI
revision: 1
match: { agents: [fakecli] }
harness: { version: [fakecli, --version], range: "` + rng + `" }
endpoint:
  kind: unix
  server: [fakeappserver, '-test.run=^TestFakeAppServerProcess$', 'unix://{{.socket}}']
  launch_args: [--remote, 'unix://{{.socket}}']
  health: initialize
capabilities: [chat]
`
		if err := os.WriteFile(filepath.Join(cfg.AdapterDir, adapter+".yaml"), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	bin := cfg.LoginPath(t.Context())
	install := func(version string) {
		if err := os.WriteFile(filepath.Join(bin, "fakecli"), []byte("#!/bin/sh\necho "+version+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	install("1.4.0")
	first := New(cfg)
	if first.EndpointArgs("fakecli", id, "") == nil {
		t.Fatal("server did not start")
	}
	t.Cleanup(func() { first.Forget(id) })
	install("2.0.0")
	var looks atomic.Int32
	cfg.Sessions = recoverySessions(func(context.Context, string) (session.Session, error) {
		if looks.Add(1) <= 2 {
			return session.Session{}, errors.New("the list could not be read")
		}
		return session.Session{ID: id, Agent: "fakecli", Managed: true, Command: []string{"fakecli"}}, nil
	})
	next := New(cfg)
	t.Cleanup(next.Stop)
	s := next.track(session.Session{ID: id, Agent: "fakecli", Managed: true, Command: []string{"fakecli"}})
	if s == nil || s.ad == nil {
		t.Fatal("the session is not served")
	}
	s.begin()
	<-s.ready
	ep, ok := next.endpointFor(t.Context(), id)
	if !ok || ep.adapter != "fakecliv1" {
		t.Fatalf("restored %q (%v), want the running agent's endpoint", ep.adapter, ok)
	}
	if s.ad.Adapter.Adapter != ep.adapter || s.version != "1.4.0" || s.gateFailed() || s.env.Endpoint != ep.url() {
		t.Fatalf("served by %s as version %q on %q, want %s, 1.4.0 and %q", s.ad.Adapter.Adapter, s.version, s.env.Endpoint, ep.adapter, ep.url())
	}
}

// A caller whose request ended starts nothing, whether the session was
// there already or its build ended at the same moment.
func TestAnEndedRequestStartsNoSession(t *testing.T) {
	const id = "s_abcdefghij"
	info := session.Session{ID: id, Agent: "claude", Managed: true}
	e := New(Config{TogoHome: t.TempDir(), Sessions: fakeSessions{id: info}})
	t.Cleanup(func() { e.Stop(); e.Unload(id) })
	s := e.track(info)
	ended, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := e.session(ended, id); !errors.Is(err, context.Canceled) {
		t.Errorf("a session there already: %v", err)
	}
	b := &building{done: make(chan struct{}), s: s}
	close(b.done)
	for range 100 { // either ready case may be picked
		if _, err := e.begun(ended, nil, b); !errors.Is(err, context.Canceled) {
			t.Fatalf("a build that just ended: %v", err)
		}
	}
	if e.Serving(id) {
		t.Fatal("the session was started for a request that had ended")
	}
}
