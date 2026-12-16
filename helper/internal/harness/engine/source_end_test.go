package engine

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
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
			s.mappers = map[string]harness.Mapper{"": endMapper{}}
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

type endMapper struct{ harness.Mapper }

func (endMapper) SourceProgress() harness.SourceProgress {
	return harness.SourceProgress{Conversation: "main", Native: "old"}
}

func TestSourceEndEmptyOpenCode(t *testing.T) {
	for _, tt := range []struct{ agent, empty, unknown string }{
		{"opencode", "[]", "null"},
		{"opencode2", `{"data":[]}`, `{}`},
	} {
		t.Run(tt.agent, func(t *testing.T) {
			e, s := endSession(t, tt.agent, "events")
			for _, body := range []string{tt.empty, tt.unknown} {
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(body)) }))
				s.env.Endpoint = server.URL
				m, err := e.SourceEnd(t.Context(), s.id)
				server.Close()
				if body == tt.empty {
					if err != nil || !m.Empty || m.Identity == "" || m.Conversation != "main" {
						t.Fatalf("empty %+v %v", m, err)
					}
				} else if err == nil || m.Empty {
					t.Fatalf("unknown %+v %v", m, err)
				}
			}
		})
	}
}

func TestSourceEndFirstClaudePrompt(t *testing.T) {
	e, s := endSession(t, "claude", "transcript")
	s.conv = ""
	dir := t.TempDir()
	path := filepath.Join(dir, "main.jsonl")
	s.env = harness.Env{SessionID: s.id, Cwd: dir}
	rendered, _ := json.Marshal(spec.File{Path: path})
	s.feeds["transcript"].rendered = string(rendered)
	if _, err := e.SourceEnd(t.Context(), s.id); err == nil {
		t.Fatal("unconfirmed file is not a mark")
	}
	raw, _ := json.Marshal(map[string]string{"session_id": "main", "transcript_path": path, "hook_event_name": "SessionStart"})
	s.last = map[string]json.RawMessage{"hooks": raw}
	m, err := e.SourceEnd(t.Context(), s.id)
	if err != nil || m.Conversation != "main" || m.MissingAt.IsZero() || !m.Empty {
		t.Fatalf("first %+v %v", m, err)
	}
	if err := os.WriteFile(path, []byte("{}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	next, err := e.SourceEnd(t.Context(), s.id)
	if err != nil || next.Empty || next.FileKey != m.FileKey || next.Position != 3 {
		t.Fatalf("new %+v %v", next, err)
	}
}
