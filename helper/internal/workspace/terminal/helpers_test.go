package terminal

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/adapters/hookstyle"
	"github.com/gettogo/togo/helper/internal/harness/engine"
	"github.com/gettogo/togo/helper/internal/harness/source/httpsrc"
	"github.com/gettogo/togo/helper/internal/session"
	"github.com/gettogo/togo/helper/internal/wire/workspace"
	"github.com/gettogo/togo/helper/internal/workspace/store"

	// The adapters whose recorded material the tests read.
	_ "github.com/gettogo/togo/helper/internal/harness/adapters/claude"
	_ "github.com/gettogo/togo/helper/internal/harness/adapters/codex"
	_ "github.com/gettogo/togo/helper/internal/harness/adapters/crush"
	_ "github.com/gettogo/togo/helper/internal/harness/adapters/droid"
	_ "github.com/gettogo/togo/helper/internal/harness/adapters/opencode"
	_ "github.com/gettogo/togo/helper/internal/harness/adapters/pi"
)

const host = "host-test"

var t0 = time.Date(2026, 12, 16, 9, 0, 0, 0, time.UTC)

// openStore opens a store as the daemon does: ids are random, so a second
// process over the same file never repeats one.
func openStore(t testing.TB, dir string) *store.Store {
	t.Helper()
	st, err := store.Open(context.Background(), store.Options{Dir: dir, HostID: host, Now: time.Now,
		NewID: func() string {
			b := make([]byte, 12)
			rand.Read(b)
			return hex.EncodeToString(b)
		}})
	if err != nil {
		t.Fatal(err)
	}
	return st
}

// rig is a Terminal over a real store, with a session list and processes
// the test controls.
type rig struct {
	t    testing.TB
	dir  string
	st   *store.Store
	term *Terminal
	mu   sync.Mutex
	inc  map[string]Incarnation
	info map[string]session.Session
	logs []string
	// starts, when set, is what the daemon puts between the kernel and
	// the Terminal; flicker moves each read's wall start a second back and
	// forth, as a clock being set does.
	starts  *Starts
	flicker int
	// panes is the pid a look that finds no process still sees.
	panes map[string]int
}

func newRig(t testing.TB, dir string, opt Options) *rig {
	t.Helper()
	r := &rig{t: t, dir: dir, inc: map[string]Incarnation{}, info: map[string]session.Session{}, panes: map[string]int{}}
	r.st = openStore(t, dir)
	opt.Incarnation = func(_ context.Context, id string) (Incarnation, error) {
		r.mu.Lock()
		defer r.mu.Unlock()
		inc, ok := r.inc[id]
		if !ok {
			return Incarnation{PID: r.panes[id]}, errors.New("no pane")
		}
		if r.flicker > 0 {
			r.flicker++
			inc.Started = inc.Started.Add(time.Duration(r.flicker%2) * time.Second)
		}
		if r.starts != nil {
			inc = r.starts.Of(inc)
		}
		return inc, nil
	}
	opt.Resolve = func(_ context.Context, id string) (session.Session, error) {
		r.mu.Lock()
		defer r.mu.Unlock()
		if s, ok := r.info[id]; ok {
			return s, nil
		}
		return session.Session{}, session.ErrNotFound
	}
	opt.Logf = func(format string, args ...any) {
		r.mu.Lock()
		r.logs = append(r.logs, format)
		r.mu.Unlock()
	}
	r.term = New(opt)
	r.term.Attach(r.st)
	return r
}

func (r *rig) session(id, agent, cwd string, pid int) {
	r.mu.Lock()
	r.info[id] = session.Session{ID: id, Name: id, Agent: agent, Cwd: cwd, Status: "running", Managed: true}
	r.inc[id] = Incarnation{PID: pid, Started: t0.Add(time.Duration(pid) * time.Second)}
	r.mu.Unlock()
}

// shown is the conversation the Terminal has the session show, "" when
// none or while its chat is not placed yet (ids.go).
func (r *rig) shown(session string) string {
	ch := make(chan string, 1)
	if r.term.ask(context.Background(), func() {
		id := ""
		if s := r.term.sessions[session]; s != nil && len(s.held) == 0 {
			id = s.current
		}
		ch <- id
	}) != nil {
		return ""
	}
	return <-ch
}

func (r *rig) flush() {
	r.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := r.term.Flush(ctx); err != nil {
		r.t.Fatalf("flush: %v", err)
	}
}

// close ends the Terminal and the store, as the daemon does on its way out.
func (r *rig) close() {
	r.term.Close()
	if err := r.st.Close(); err != nil {
		r.t.Fatal(err)
	}
}

func (r *rig) logged(part string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, l := range r.logs {
		if strings.Contains(l, part) {
			return true
		}
	}
	return false
}

// state is everything the store serves, read the way a client reads it,
// and checked against the stream's own decoding rules.
type state struct {
	convs    map[string]*workspace.Conversation
	runs     map[string]*workspace.Run
	requests map[string]*workspace.Request
	messages map[string][]*workspace.Message // by conversation, in position order
}

func read(t testing.TB, st *store.Store) state {
	t.Helper()
	ctx := context.Background()
	s := state{convs: map[string]*workspace.Conversation{}, runs: map[string]*workspace.Run{},
		requests: map[string]*workspace.Request{}, messages: map[string][]*workspace.Message{}}
	page := ""
	for {
		p, err := st.Snapshot(ctx, store.SnapshotRequest{Page: page, Recent: 1})
		if err != nil {
			t.Fatal(err)
		}
		for _, it := range decode(t, p.Items) {
			switch v := it.(type) {
			case *workspace.Conversation:
				s.convs[v.ID] = v
			case *workspace.Run:
				s.runs[v.ID] = v
			case *workspace.Request:
				s.requests[v.ID] = v
			}
		}
		if p.Next == "" {
			break
		}
		page = p.Next
	}
	for id := range s.convs {
		after := ""
		for {
			p, err := st.History(ctx, store.HistoryRequest{ConversationID: id, Direction: "after", MessageID: after, Limit: 500})
			if err != nil {
				t.Fatal(err)
			}
			items := decode(t, p.Items)
			for _, it := range items {
				m := it.(*workspace.Message)
				s.messages[id] = append(s.messages[id], m)
				after = m.ID
			}
			if len(items) < 500 {
				break
			}
		}
	}
	return s
}

// decode sends items through the stream's own decoder, which turns a
// record a client could not read into a bare identity.
func decode(t testing.TB, items workspace.Items) workspace.Items {
	t.Helper()
	b, err := json.Marshal(items)
	if err != nil {
		t.Fatal(err)
	}
	var out workspace.Items
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	for i, it := range out {
		if _, bare := it.(*workspace.Unreadable); bare {
			one, _ := json.Marshal(items[i])
			t.Fatalf("record %d is not readable by a client: %.1200s", i, one)
		}
	}
	return out
}

// conversationOf is the one conversation of a native id in a session.
func (s state) conversationOf(t testing.TB, session, native string) *workspace.Conversation {
	t.Helper()
	c := s.convs[ConversationID(host, session, native)]
	if c == nil {
		t.Fatalf("no conversation for %s/%s; have %d", session, native, len(s.convs))
	}
	return c
}

// mapped runs recorded records through an adapter's own mapper and returns
// what the engine would publish, one batch per record: the conversation
// the mapper names, and a new generation whenever it names another, as
// the engine starts the chat over then.
func mapped(t testing.TB, sessionID, mapperName string, env harness.Env, recs []harness.Record) []engine.Published {
	t.Helper()
	f, ok := harness.LookupMapper(mapperName)
	if !ok {
		t.Fatalf("no mapper %s", mapperName)
	}
	m := f(env)
	var out []engine.Published
	var gen uint64
	last, said := "", ""
	for _, rec := range recs {
		items, ops := m.Map(rec)
		st := m.State()
		conv, named := st[harness.StateConversation], true
		if conv == "" {
			conv, named = st["harness_session"], false
		}
		if conv != last && last != "" {
			gen++
		}
		last = conv
		var status *harness.StatusBlock
		for _, op := range ops {
			if op.Op == harness.OpStatus && op.Status != nil {
				status = op.Status
			}
		}
		adapter, title := strings.Split(mapperName, ".")[0], engine.ConversationTitle(st)
		if len(items) == 0 && status == nil {
			// A title alone is told when it changed, as the engine does.
			if title != "" && title != said && conv != "" {
				said = title
				out = append(out, engine.Published{Session: sessionID, Adapter: adapter, Conversation: conv, Named: named, Title: title, Generation: gen})
			}
			continue
		}
		said = title
		out = append(out, engine.Published{Session: sessionID, Adapter: adapter, Conversation: conv,
			Named: named, Title: title, Generation: gen, Mapped: true, Items: items, Status: status})
	}
	return out
}

func lines(t testing.TB, path, src string, file string) []harness.Record {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(nil, 4<<20)
	var out []harness.Record
	for i := 0; sc.Scan(); i++ {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		out = append(out, harness.Record{Source: src, File: file, At: t0.Add(time.Duration(i) * time.Second),
			Data: json.RawMessage(append([]byte(nil), line...))})
	}
	return out
}

// sse reads a recorded event stream as the sse runner would.
func sse(t testing.TB, path string) []harness.Record {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	p := httpsrc.NewParser(bytes.NewReader(b))
	var out []harness.Record
	for i := 0; ; i++ {
		ev, err := p.Next()
		if errors.Is(err, io.EOF) {
			return out
		}
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, harness.Record{Source: "events", At: t0.Add(time.Duration(i) * 50 * time.Millisecond), Data: json.RawMessage(ev.Data)})
	}
}

// codexRecords wraps the recorded resume answers as the rpc feed does.
func codexRecords(t testing.TB, path string) []harness.Record {
	t.Helper()
	recs := lines(t, path, "appserver", "")
	for i, r := range recs {
		var m struct {
			Method string          `json:"method"`
			Result json.RawMessage `json:"result"`
		}
		json.Unmarshal(r.Data, &m)
		if m.Method == "" && len(m.Result) > 0 {
			recs[i].Data, _ = json.Marshal(map[string]any{"method": "thread/resume", "params": map[string]json.RawMessage{"result": m.Result}})
		}
	}
	return recs
}

func adapterData(parts ...string) string {
	return filepath.Join(append([]string{"..", "..", "harness", "adapters"}, parts...)...)
}

func publish(term *Terminal, batches []engine.Published) {
	for _, p := range batches {
		term.Published(p)
	}
}

// hooks reads recorded hook payloads as the hook bus hands them on.
func hooks(t testing.TB, dialect, path string) []harness.Record {
	t.Helper()
	d, ok := hookstyle.For(dialect)
	if !ok {
		t.Fatalf("no dialect %s", dialect)
	}
	var out []harness.Record
	for _, r := range lines(t, path, "hooks", "") {
		var c struct {
			Event   string          `json:"event"`
			Payload json.RawMessage `json:"payload"`
		}
		if json.Unmarshal(r.Data, &c) != nil || c.Event == "" {
			continue
		}
		_, norm, err := hookstyle.Normalize(d, c.Event, c.Payload)
		if err != nil {
			t.Fatal(err)
		}
		r.Data = norm
		out = append(out, r)
	}
	return out
}
