package engine

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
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
// session is built again with the adapter it names.
func TestAStreamIsFollowedWithTheAdapterOfTheAgentThatRuns(t *testing.T) {
	t.Parallel()
	const id = "s_streamadap"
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
	e.ServeStream(t.Context(), id)
	waitFor(t, func() bool { return srv.streams.Load() == 1 })
	d, err := e.Describe(t.Context(), id)
	if err != nil || d.Adapter == nil || d.Adapter.ID != "fakestrm2" || d.Adapter.HarnessVersion != "2.2.5" {
		t.Fatalf("served as %+v (%v), want fakestrm2 2.2.5", d.Adapter, err)
	}
	if s.ctx.Err() == nil {
		t.Error("the session with the wrong adapter was not ended")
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
