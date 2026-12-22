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

func init() {
	harness.RegisterAdapterFile("fakestream", []byte(`
adapter: fakestream
name: Stream
revision: 1
match: { agents: [fakestream] }
harness: { version: [fakestream, --version], pattern: '(\d+\.\d+\.\d+)', range: ">=1 <2" }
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
	list := fakeSessions{}
	for _, id := range ids {
		list[id] = session.Session{ID: id, Agent: "fakestream", Managed: true, Command: []string{"fakestream"}}
	}
	e := New(Config{Sessions: list, Typist: &seqPane{}, Home: t.TempDir(), TogoHome: t.TempDir(),
		LoginPath: func(context.Context) string { return "/bin:/usr/bin" }})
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
