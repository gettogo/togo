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
	"sync"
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
	t.Parallel()
	for _, c := range []struct {
		name    string
		id      string // its own: the hook bus is shared by the process
		records int
		notice  bool
	}{{"a full answer", "s_fakehistfu", 2, true}, {"a short answer", "s_fakehistsh", 1, false}} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			id := c.id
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
			// The live record alone can make up the count: the conversation
			// is saved and its past read in the background.
			waitFor(t, func() bool { return e.loadConversation(id) == "A" })
			waitFor(t, func() bool { state, _, ok := e.HistoryRead(id); return ok && state != HistoryLoading })
			if _, notice := chat(); notice != c.notice {
				t.Errorf("notice shown = %v, want %v", notice, c.notice)
			}
		})
	}
}

func init() {
	harness.RegisterAdapterFile("fakehistb", []byte(`
adapter: fakehistb
name: HistB
revision: 1
match: { agents: [fakehistb] }
capabilities: [chat, chat.history]
feeds:
  events:
    hook: { events: [Event] }
    history: { path: '/log/{{.conversation}}?limit=60', full: 60 }
    mapper: fake.events
    stability: documented
`))
}

// A conversation of 60 messages whose older half has long tool outputs
// (30 messages of 75 KB, 2.25 MB) is an answer over the 2 MiB a read may
// take (source/httpsrc MaxBody). The read must not fail whole: it asks
// again for fewer messages, shows the newest that fit and says that
// earlier ones are not shown. The newest half is short, so the slice that
// fits is cheap to restore; the size of the first answer is the point.
func TestAnAnswerOverTheReadCapIsAskedAgainForFewerMessages(t *testing.T) {
	t.Parallel()
	const id = "s_fakehistbg"
	home, togo := t.TempDir(), t.TempDir()
	const total, size = 60, 75 << 10 // the oldest 30 are 75 KB each, 2.25 MB; the newest 30 are short
	big := strings.Repeat("x", size)
	var records []string
	for i := 1; i <= total; i++ {
		filler := ""
		if i <= total/2 {
			filler = big
		}
		records = append(records, histEvent(fmt.Sprintf("e%d", i), "A", fmt.Sprintf("a%d", i), fmt.Sprintf("said %d %s", i, filler)))
	}
	var mu sync.Mutex
	var limits []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		mu.Lock()
		limits = append(limits, r.URL.Query().Get("limit"))
		mu.Unlock()
		if limit <= 0 || limit > total {
			limit = total
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, "[%s]", strings.Join(records[total-limit:], ","))
	}))
	t.Cleanup(srv.Close)
	e := New(Config{
		Sessions: fakeSessions{id: session.Session{ID: id, Agent: "fakehistb", Managed: true, Cwd: home, Command: []string{"fakehistb"}}},
		Typist:   &seqPane{}, Marker: &fakeMarker{}, Home: home, TogoHome: togo,
		LoginPath: func(context.Context) string { return "/bin:/usr/bin" },
		Log:       &Log{NewEpoch: func() string { return "e1" }}, Scale: 0.1,
	})
	t.Cleanup(func() { e.Forget(id) })
	u, _ := url.Parse(srv.URL)
	port, _ := strconv.Atoi(u.Port())
	e.eps.mu.Lock()
	e.eps.byID = map[string]endpoint{id: {kind: spec.EndpointHTTP, port: port, adapter: "fakehistb"}}
	e.eps.mu.Unlock()
	ctx := context.Background()
	if _, err := e.Describe(ctx, id); err != nil {
		t.Fatal(err)
	}
	chat := func() (users int, newest, oldest string, notice bool) {
		res, err := e.Open(ctx, &fakeSub{done: make(chan struct{})}, id, 0, 1000)
		if err != nil {
			t.Fatal(err)
		}
		for _, it := range res.Items {
			switch {
			case it.User != nil:
				users++
				w := strings.Fields(it.User.Text)
				if len(w) > 1 {
					n, _ := strconv.Atoi(w[1])
					if newest == "" || n > atoiOr(newest) {
						newest = w[1]
					}
					if oldest == "" || n < atoiOr(oldest) {
						oldest = w[1]
					}
				}
			case it.Notice != nil && it.Notice.Text == olderInTerminal:
				notice = true
			}
		}
		return
	}
	deliver(id, json.RawMessage(histEvent("e60", "A", "a60", "said 60 ")))
	waitFor(t, func() bool { n, _, _, notice := chat(); return n > 1 && notice })
	n, newest, oldest, _ := chat()
	if newest != "60" || n < 10 || n >= total {
		t.Errorf("the chat shows %d messages from %s to %s, want the newest ones only", n, oldest, newest)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(limits) < 2 || len(limits) > 8 {
		t.Errorf("the route was asked %v, want a bounded number of smaller limits", limits)
	}
}

func atoiOr(s string) int { n, _ := strconv.Atoi(s); return n }
