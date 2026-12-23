package engine

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/spec"
	"github.com/gettogo/togo/helper/internal/session"
)

// fakestream has one adapter; fakestrm one per major version, as OpenCode.
func init() {
	for _, f := range []struct{ adapter, agent, versions string }{
		{"fakestream", "fakestream", ">=1 <2"}, {"fakestrm1", "fakestrm", ">=1 <2"}, {"fakestrm2", "fakestrm", ">=2 <3"},
	} {
		harness.RegisterAdapterFile(f.adapter, []byte(`
adapter: `+f.adapter+`
name: Stream
revision: 1
match: { agents: [`+f.agent+`] }
harness: { version: [fakeharness, --version], pattern: '(\d+\.\d+\.\d+)', range: "`+f.versions+`" }
capabilities: [chat, chat.stream]
endpoint: { kind: http, launch_args: [--port, '{{.port}}'], health: / }
feeds:
  events:
    sse: { path: /events }
    history: { path: '/log/{{.conversation}}', items: .data }
    mapper: fake.events
    stability: documented
`))
	}
}

// streamServer is an agent's own server: a stream that says nothing, and a
// past that is given once let go of.
type streamServer struct {
	port                   int
	streams, reading, peak atomic.Int64
	letGo                  chan struct{}
}

func newStreamServer(t *testing.T) *streamServer {
	t.Helper()
	s := &streamServer{letGo: make(chan struct{})}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/events":
			s.streams.Add(1)
			w.WriteHeader(http.StatusOK)
			w.(http.Flusher).Flush()
			<-r.Context().Done()
		case strings.HasPrefix(r.URL.Path, "/log/"):
			n := s.reading.Add(1)
			defer s.reading.Add(-1)
			for p := s.peak.Load(); n > p && !s.peak.CompareAndSwap(p, n); p = s.peak.Load() {
			}
			select {
			case <-s.letGo:
			case <-r.Context().Done():
				return
			}
			conv := strings.TrimPrefix(r.URL.Path, "/log/")
			fmt.Fprintf(w, `{"data":[%s]}`, histEvent("e1", conv, "a1", "said in "+conv))
		}
	}))
	t.Cleanup(func() { srv.CloseClientConnections(); srv.Close() })
	u, _ := url.Parse(srv.URL)
	s.port, _ = strconv.Atoi(u.Port())
	return s
}

func (s *streamServer) endpoint() endpoint {
	return endpoint{kind: spec.EndpointHTTP, port: s.port, adapter: "fakestream", version: "1.0.0", recovered: true}
}

func streamEngine(t *testing.T, ids ...string) *Engine {
	t.Helper()
	return streamEngineOf(t, "fakestream", "1.0.0", ids...)
}

// streamEngineOf serves sessions of an agent whose program installed now is
// of the given version.
func streamEngineOf(t *testing.T, agent, version string, ids ...string) *Engine {
	t.Helper()
	list, bin := fakeSessions{}, fakeBin(t, version)
	for _, id := range ids {
		list[id] = session.Session{ID: id, Agent: agent, Managed: true, Command: []string{agent}}
	}
	e := New(Config{Sessions: list, Typist: &seqPane{}, Home: t.TempDir(), TogoHome: t.TempDir(),
		LoginPath: func(context.Context) string { return bin + ":/bin:/usr/bin" }, Scale: 0.05})
	t.Cleanup(func() {
		e.Stop()
		for _, id := range ids {
			e.Forget(id)
		}
	})
	return e
}

func fakeInfo(id string) session.Session {
	return session.Session{ID: id, Agent: "fakestream", Managed: true, Command: []string{"fakestream"}}
}

// The agent's address could not be restored while its session was built. A
// later look finds it, and the session is followed from then on.
func TestAStreamIsFollowedOnceItsEndpointIsRestored(t *testing.T) {
	t.Parallel()
	const id = "s_streamlate"
	srv, e := newStreamServer(t), streamEngine(t, id)
	for range 2 {
		e.ServeStream(t.Context(), id)
	}
	if e.Serving(id) || srv.streams.Load() != 0 {
		t.Fatal("a session with no address is served")
	}
	e.eps.mu.Lock()
	e.eps.byID = map[string]endpoint{id: srv.endpoint()}
	e.eps.mu.Unlock()
	e.ServeStream(t.Context(), id)
	waitFor(t, func() bool { return srv.streams.Load() == 1 })
	if !e.Serving(id) {
		t.Fatal("the session is not served")
	}
}

// A helper that starts finds ten sessions with a conversation to read. All
// their streams are followed at once; their histories are read a few at a
// time, and the one a client opens waits for none of the others.
func TestHistoriesOfFollowedStreamsAreReadAFewAtATime(t *testing.T) {
	t.Parallel()
	var ids []string
	for i := range 10 {
		ids = append(ids, "s_streamman"+string(rune('a'+i)))
	}
	srv, e := newStreamServer(t), streamEngine(t, ids...)
	e.eps.byID = map[string]endpoint{}
	for i, id := range ids {
		e.eps.byID[id] = srv.endpoint()
		e.saveConversation(id, "conv"+strconv.Itoa(i))
	}
	for _, id := range ids {
		e.ServeStream(t.Context(), id)
	}
	waitFor(t, func() bool { return srv.streams.Load() == 10 && srv.reading.Load() >= historiesAtOnce })
	time.Sleep(300 * time.Millisecond) // time for any other to begin
	if n := srv.peak.Load(); n != historiesAtOnce {
		t.Fatalf("%d histories read at once, want %d", n, historiesAtOnce)
	}
	for _, id := range ids {
		if _, err := e.Describe(t.Context(), id); err != nil {
			t.Fatal(err)
		}
	}
	waitFor(t, func() bool { return srv.reading.Load() == 10 }) // opened: none waits
	close(srv.letGo)
	for i, id := range ids {
		waitFor(t, func() bool {
			items, _, _ := e.log.Since(id, 0, 50)
			return len(items) == 1 && items[0].User != nil && items[0].User.Text == "said in conv"+strconv.Itoa(i)
		})
	}
}

// The agent that runs is of another major version than the program installed
// now, and its address could not be restored while its session was built, so
// the session took the installed one's adapter. Once the address is found the
// session is built again with the adapter it names, whoever comes first: the
// sweep that follows streams, a client that opens the chat before it, or
// several of both at once.
func TestAStreamIsFollowedWithTheAdapterOfTheAgentThatRuns(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		id              string
		sweeps, clients int
	}{"the sweep": {"s_streamadaa", 1, 0}, "a client": {"s_streamadab", 0, 1}, "both at once": {"s_streamadac", 8, 8}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			id := tt.id
			srv, e := newStreamServer(t), streamEngineOf(t, "fakestrm", "1.4.0", id)
			e.ServeStream(t.Context(), id)
			e.mu.Lock()
			s := e.sessions[id]
			e.mu.Unlock()
			if s == nil || s.ad == nil || s.ad.Adapter.Adapter != "fakestrm1" {
				t.Fatalf("built as %+v, want the installed version's adapter", s)
			}
			ep := srv.endpoint()
			ep.adapter, ep.version = "fakestrm2", "2.2.5"
			e.eps.mu.Lock()
			e.eps.byID = map[string]endpoint{id: ep}
			e.eps.mu.Unlock()
			served := func(d harness.Descriptor, err error) {
				if err != nil || d.Adapter == nil || d.Adapter.ID != "fakestrm2" || d.Adapter.HarnessVersion != "2.2.5" {
					t.Errorf("served as %+v (%v), want fakestrm2 2.2.5", d.Adapter, err)
				}
			}
			var all sync.WaitGroup
			for range tt.sweeps {
				all.Go(func() { e.ServeStream(t.Context(), id) })
			}
			for range tt.clients {
				all.Go(func() { served(e.Describe(t.Context(), id)) })
			}
			all.Wait()
			waitFor(t, func() bool { return srv.streams.Load() >= 1 })
			served(e.Describe(t.Context(), id))
			e.ServeStream(t.Context(), id)
			time.Sleep(100 * time.Millisecond) // time for a second stream
			if n := srv.streams.Load(); n != 1 {
				t.Errorf("%d streams were opened, want one", n)
			}
			if s.ctx.Err() == nil {
				t.Error("the session with the wrong adapter was not ended")
			}
		})
	}
}

// An app leaves the chat while another look is restoring its address.
// The cancelled request must not make the installed version permanent.
func TestCancelledDescribeLeavesTheStreamForTheSweep(t *testing.T) {
	t.Parallel()
	const id = "s_streamleft"
	srv, e := newStreamServer(t), streamEngineOf(t, "fakestrm", "1.4.0", id)
	e.ServeStream(t.Context(), id) // no address yet
	func() {
		defer e.endpointOps.lock(id)()
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		done := make(chan error, 1)
		go func() {
			_, err := e.Describe(ctx, id)
			done <- err
		}()
		waitFor(t, func() bool {
			e.endpointOps.mu.Lock()
			defer e.endpointOps.mu.Unlock()
			return e.endpointOps.byID[id].users == 2
		})
		ep := srv.endpoint()
		ep.adapter, ep.version = "fakestrm2", "2.2.5"
		e.eps.mu.Lock()
		e.eps.byID = map[string]endpoint{id: ep}
		e.eps.mu.Unlock()
		cancel()
		if err := <-done; !errors.Is(err, context.Canceled) || e.Serving(id) {
			t.Errorf("cancelled Describe returned %v, serving %v", err, e.Serving(id))
		}
	}()

	e.ServeStream(t.Context(), id)
	d, err := e.Describe(t.Context(), id)
	if err != nil || d.Adapter == nil || d.Adapter.ID != "fakestrm2" {
		t.Fatalf("served as %+v (%v), want the running agent's adapter", d.Adapter, err)
	}
	waitFor(t, func() bool { return srv.streams.Load() == 1 })
}

// A lookup has the old pointer when a session is removed. Stop the
// removal after the engine lets go of it but before its context ends.
func TestAClaimCannotReturnADetachedSession(t *testing.T) {
	t.Parallel()
	for _, claimed := range []bool{false, true} {
		t.Run(fmt.Sprintf("already claimed %t", claimed), func(t *testing.T) {
			const id = "s_streamgone"
			e := streamEngine(t) // no longer in the session list
			s := e.track(fakeInfo(id))
			if claimed {
				if _, first, err := e.claimed(t.Context(), s, nil, nil); err != nil || !first {
					t.Fatal("could not claim the current session", err)
				}
			}

			e.menuMu.Lock()
			removed := make(chan struct{})
			defer func() {
				e.menuMu.Unlock()
				<-removed
			}()
			go func() {
				e.Forget(id)
				close(removed)
			}()
			waitFor(t, func() bool {
				e.mu.Lock()
				defer e.mu.Unlock()
				return e.sessions[id] == nil
			})
			if got, first, err := e.claimed(t.Context(), s, nil, nil); got != nil || first || !errors.Is(err, session.ErrNotFound) {
				t.Fatalf("returned detached session %t, first %t, err %v", got == s, first, err)
			}
		})
	}
}

// The terminal never listens on the port it was given. The stream opened at
// its launch is taken over all the same, and the chat says its records cannot
// be read instead of loading for good.
func TestALaunchStreamThatNeverOpensIsAFailedRead(t *testing.T) {
	t.Parallel()
	const id = "s_streamdeaf"
	e := streamEngine(t, id)
	if args := e.EndpointArgs("fakestream", id, ""); len(args) != 2 {
		t.Fatalf("launch args %q", args)
	}
	e.ServeStream(t.Context(), id)
	waitFor(t, func() bool {
		state, reason, ok := e.HistoryRead(id)
		return ok && state == HistoryUnavailable && reason == whyFeedFails
	})
}
