package engine

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/source"
	"github.com/gettogo/togo/helper/internal/harness/spec"
)

func endSession(t *testing.T, agent, name string) (*Engine, *sess) {
	t.Helper()
	s := &sess{id: "s", ctx: t.Context(), ad: &adapter{Adapter: &spec.Adapter{Adapter: agent}, origin: "built-in"}, conv: "main", gateOK: true, feeds: map[string]*feedRun{name: {name: name}}}
	e := &Engine{sessions: map[string]*sess{s.id: s}}
	return e, s
}

func TestSourceEndRechecksAfterIO(t *testing.T) {
	for _, tc := range []string{"lag", "move", "restart", "cancel"} {
		t.Run(tc, func(t *testing.T) {
			e, s := endSession(t, "opencode2", "events")
			s.mappedLocked(harness.Record{Source: "events", Data: []byte(`{"type":"session.message","conversation":"main","data":{"id":"old"}}`)})
			s.mappedLocked(harness.Record{Source: "events", Data: []byte(`{"type":"session.inbox.enqueued","data":{"sessionID":"child","inboxID":"child-msg"}}`)})
			started := make(chan struct{})
			release := make(chan struct{})
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				close(started)
				<-release
				w.Write([]byte(`{"data":[{"id":"new"}]}`))
			}))
			defer server.Close()
			s.env.Endpoint = server.URL
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			type result struct {
				end source.End
				err error
			}
			done := make(chan result, 1)
			go func() { end, err := e.SourceEnd(ctx, s.id); done <- result{end, err} }()
			select {
			case <-started:
			case <-time.After(time.Second):
				close(release)
				t.Fatal("no history request")
			}
			if !s.mu.TryLock() {
				close(release)
				t.Fatal("holding session lock over I/O")
			}
			switch tc {
			case "move":
				s.convGen++
			case "restart":
				e.mu.Lock()
				delete(e.sessions, s.id)
				e.mu.Unlock()
			case "cancel":
				cancel()
			}
			s.mu.Unlock()
			if tc != "cancel" {
				close(release)
			} else {
				defer close(release)
			}
			select {
			case r := <-done:
				if tc == "lag" {
					if r.err != nil || r.end.Native != "new" || r.end.Read.Native != "old" || r.end.Conversation != "main" || r.end.Identity == "" || r.end.Feed != "events" {
						t.Fatalf("%+v", r)
					}
				} else if r.err == nil || r.end.Identity != "" {
					t.Fatalf("stale mark %+v", r)
				}
			case <-time.After(time.Second):
				t.Fatal("probe did not return")
			}
		})
	}
}

func TestSourceEndUnavailable(t *testing.T) {
	e, s := endSession(t, "unknown", "session")
	if _, err := e.SourceEnd(t.Context(), s.id); !errors.Is(err, source.ErrNoEnd) {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Millisecond)
	defer cancel()
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := e.SourceEnd(ctx, s.id); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
}
