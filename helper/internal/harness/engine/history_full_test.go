package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/spec"
	"github.com/gettogo/togo/helper/internal/session"
)

func init() {
	harness.RegisterAdapterFile("fakehistf", []byte(`
adapter: fakehistf
name: HistF
revision: 1
match: { agents: [fakehistf] }
capabilities: [chat, chat.history]
feeds:
  events:
    hook: { events: [Event] }
    history: { path: '/log/{{.conversation}}?limit=2', full: 2 }
    mapper: fake.events
    stability: documented
`))
}

// A route that cannot be paged answers with its newest records. When the
// answer is as long as the limit asked for, older records may exist that
// were not read, and the chat says so; a shorter answer is the whole past.
func TestAFullAnswerOfAnUnpagedRouteSaysOlderMessagesAreNotShown(t *testing.T) {
	for _, c := range []struct {
		name    string
		records int
		notice  bool
	}{{"a full answer", 2, true}, {"a short answer", 1, false}} {
		t.Run(c.name, func(t *testing.T) {
			const id = "s_fakehistfn"
			home, togo := t.TempDir(), t.TempDir()
			var records []string
			for i := 1; i <= c.records; i++ {
				records = append(records, histEvent(fmt.Sprintf("e%d", i), "A", fmt.Sprintf("a%d", i), fmt.Sprintf("said %d", i)))
			}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				fmt.Fprintf(w, "[%s]", strings.Join(records, ","))
			}))
			t.Cleanup(srv.Close)
			e := New(Config{
				Sessions: fakeSessions{id: session.Session{ID: id, Agent: "fakehistf", Managed: true, Cwd: home, Command: []string{"fakehistf"}}},
				Typist:   &seqPane{}, Marker: &fakeMarker{}, Home: home, TogoHome: togo,
				LoginPath: func(context.Context) string { return "/bin:/usr/bin" },
				Log:       &Log{NewEpoch: func() string { return "e1" }}, Scale: 0.1,
			})
			t.Cleanup(func() { e.Forget(id) })
			u, _ := url.Parse(srv.URL)
			port, _ := strconv.Atoi(u.Port())
			e.eps.mu.Lock()
			e.eps.byID = map[string]endpoint{id: {kind: spec.EndpointHTTP, port: port, adapter: "fakehistf"}}
			e.eps.mu.Unlock()
			ctx := context.Background()
			if _, err := e.Describe(ctx, id); err != nil {
				t.Fatal(err)
			}
			chat := func() (texts int, notice bool) {
				res, err := e.Open(ctx, &fakeSub{done: make(chan struct{})}, id, 0, 50)
				if err != nil {
					t.Fatal(err)
				}
				for _, it := range res.Items {
					switch {
					case it.User != nil:
						texts++
					case it.Notice != nil && it.Notice.Text == olderInTerminal:
						notice = true
					}
				}
				return texts, notice
			}
			deliver(id, json.RawMessage(histEvent("e1", "A", "a1", "said 1")))
			waitFor(t, func() bool { n, _ := chat(); return n == c.records })
			if _, notice := chat(); notice != c.notice {
				t.Errorf("notice shown = %v, want %v", notice, c.notice)
			}
		})
	}
}
