package rpc

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/wire/workspace"
	"github.com/gettogo/togo/helper/internal/workspace/store"
)

// Values a trace names that the store chooses itself: the replay learns
// each from its first appearance and holds the store to it after that.
var mappedKeys = map[string]bool{
	"id": true, "conversationId": true, "messageId": true, "runId": true, "requestId": true, "draftId": true,
	"blockingRequestId": true, "originalCommandId": true, "resolutionCommandId": true, "commandId": true,
	"activeRunId": true, "latestMessageId": true, "readThroughId": true, "generation": true, "sessionId": true,
	"cursor": true, "previous": true, "after": true, "currentRev": true, "draftRev": true, "requestRev": true,
	"receiptRev": true, "runRev": true,
}

// Values that are opaque or time-dependent: present, of the same type.
var opaqueKeys = map[string]bool{
	"rev": true, "position": true, "at": true, "updatedAt": true, "startedAt": true, "endedAt": true,
	"epoch": true, "next": true, "seq": true,
}

// receiptExtras are the receipt fields the record schema allows that a
// trace may leave out.
var receiptExtras = map[string]bool{"conversationId": true, "generation": true, "runId": true, "draftId": true,
	"requestId": true, "messageId": true, "currentRev": true}

type fixtureFrame struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
	Result json.RawMessage `json:"result"`
	Error  json.RawMessage `json:"error"`
}

// replay plays a contract trace against the real server: it sends each
// call, with the store's own IDs in place of the trace's, and holds each
// reply and event to the trace's shape and values.
type replay struct {
	t    *testing.T
	f    *fixture
	c    *client
	ids  map[string]string
	sent map[string]string
	// differs holds where the store answers otherwise than the trace, and
	// what it answers, for outcomes that need an agent to happen first.
	differs map[string]any
}

func newReplay(t *testing.T, f *fixture, c *client, ids map[string]string) *replay {
	if ids == nil {
		ids = map[string]string{}
	}
	return &replay{t: t, f: f, c: c, ids: ids, sent: map[string]string{}}
}

func (r *replay) run(name string, frames int) {
	r.t.Helper()
	path := name
	if !filepath.IsAbs(path) {
		path = filepath.Join("..", "..", "..", "..", "protocol", "v1", "workspace", "fixtures", name)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		r.t.Fatal(err)
	}
	var trace struct{ Frames []fixtureFrame }
	if err := json.Unmarshal(raw, &trace); err != nil {
		r.t.Fatal(err)
	}
	if frames > 0 {
		trace.Frames = trace.Frames[:frames]
	}
	for i, fr := range trace.Frames {
		where := fmt.Sprintf("%s frame %d", name, i)
		switch {
		case fr.Method == "hello" && i > 0:
			// The trace reconnects: a new stream, as a client would.
			r.c = r.f.dial(true)
			fallthrough
		case fr.Method != "" && len(fr.ID) > 0:
			var params any
			json.Unmarshal(fr.Params, &params)
			r.sent[string(fr.ID)] = r.c.send(fr.Method, r.substitute(params))
		case fr.Method != "":
			var want any
			json.Unmarshal(fr.Params, &want)
			var got any
			json.Unmarshal(r.c.event(), &got)
			r.compare(where, want, got)
		default:
			got := r.c.await(r.sent[string(fr.ID)])
			var want, have any
			if len(fr.Error) > 0 {
				json.Unmarshal(fr.Error, &want)
				b, _ := json.Marshal(got.Error)
				json.Unmarshal(b, &have)
			} else {
				json.Unmarshal(fr.Result, &want)
				json.Unmarshal(got.Result, &have)
			}
			r.compare(where, want, have)
		}
	}
}

func (r *replay) substitute(v any) any {
	switch v := v.(type) {
	case map[string]any:
		out := map[string]any{}
		for k, x := range v {
			if s, ok := x.(string); ok && mappedKeys[k] {
				if real, ok := r.ids[s]; ok {
					out[k] = real
					continue
				}
			}
			out[k] = r.substitute(x)
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, x := range v {
			out[i] = r.substitute(x)
		}
		return out
	}
	return v
}

func (r *replay) compare(where string, want, got any) {
	r.t.Helper()
	switch w := want.(type) {
	case map[string]any:
		g, ok := got.(map[string]any)
		if !ok {
			r.t.Fatalf("%s: got %v, want an object %v", where, got, want)
		}
		for k, wv := range w {
			gv, ok := g[k]
			if !ok {
				r.t.Errorf("%s: %s missing in %v", where, k, got)
				continue
			}
			r.value(where+"."+k, k, wv, gv)
		}
		for k := range g {
			// A receipt names every record its command touched; the traces
			// show only the ones their scenario is about.
			if _, ok := w[k]; !ok && !(g["kind"] == "receipt" && receiptExtras[k]) {
				r.t.Errorf("%s: unexpected %s = %v", where, k, g[k])
			}
		}
	default:
		r.value(where, "", want, got)
	}
}

func (r *replay) value(where, key string, want, got any) {
	r.t.Helper()
	if v, ok := r.differs[where]; ok {
		want = v
	}
	switch {
	case opaqueKeys[key]:
		if fmt.Sprintf("%T", want) != fmt.Sprintf("%T", got) {
			r.t.Errorf("%s: %v is not like %v", where, got, want)
		}
	case mappedKeys[key]:
		ws, _ := want.(string)
		gs, _ := got.(string)
		if real, ok := r.ids[ws]; ok {
			if real != gs {
				r.t.Errorf("%s = %q, want %q (trace %q)", where, gs, real, ws)
			}
		} else if gs == "" {
			r.t.Errorf("%s is empty", where)
		} else {
			r.ids[ws] = gs
		}
	case key == "items" || key == "put":
		r.records(where, want.([]any), got)
	default:
		switch w := want.(type) {
		case map[string]any:
			r.compare(where, w, got)
		case []any:
			g, ok := got.([]any)
			if !ok || len(g) != len(w) {
				r.t.Errorf("%s = %v, want %v", where, got, want)
				return
			}
			for i := range w {
				r.value(fmt.Sprintf("%s[%d]", where, i), "", w[i], g[i])
			}
		default:
			if want != got {
				r.t.Errorf("%s = %v, want %v", where, got, want)
			}
		}
	}
}

// records matches each record in the trace to one the store returned, by
// kind and ID. The store may return more: it always sends complete state.
func (r *replay) records(where string, want []any, got any) {
	r.t.Helper()
	g, _ := got.([]any)
	used := map[int]bool{}
	for i, w := range want {
		wm := w.(map[string]any)
		match := -1
		for j, x := range g {
			gm, _ := x.(map[string]any)
			if used[j] || gm["kind"] != wm["kind"] {
				continue
			}
			id, _ := wm["id"].(string)
			if real, ok := r.ids[id]; (ok && gm["id"] == real) || (!ok && id != "") || (id == "" && gm["id"] == nil) {
				match = j
				break
			}
		}
		if match < 0 {
			r.t.Errorf("%s[%d]: no %v record like %v in %v", where, i, wm["kind"], w, got)
			continue
		}
		used[match] = true
		r.compare(fmt.Sprintf("%s[%d]", where, i), w, g[match])
	}
}

// seedRequest opens a question in a waiting run and returns the stored run
// and request.
func seedRequest(t *testing.T, f *fixture, conv string) (workspace.Run, workspace.Request) {
	t.Helper()
	err := f.db.RecordReading(context.Background(), store.Reading{ConversationID: conv, Feed: "transcript", Identity: "f-" + conv,
		From: 0, To: 1, Runs: []store.RunUpdate{{Native: "u", Phase: "waiting", StartedAt: time.Now()}},
		Requests: []store.RequestUpdate{{RunNative: "u", Native: "q", Question: "Run the tests?", ResponseMode: "live", State: "open",
			Action:  workspace.Action{Kind: "command", Target: "shop", Command: "npm test"},
			Choices: []workspace.Choice{{ID: "allow_once", Label: "Allow once"}, {ID: "deny", Label: "Deny"}}}}})
	if err != nil {
		t.Fatal(err)
	}
	items, _ := f.open(1 << 20).snapshot()
	var run workspace.Run
	var req workspace.Request
	for _, item := range items {
		switch x := item.(type) {
		case *workspace.Run:
			if x.ConversationID == conv {
				run = *x
			}
		case *workspace.Request:
			if x.ConversationID == conv {
				req = *x
			}
		}
	}
	if req.ID == "" {
		t.Fatal("no request seeded")
	}
	return run, req
}

func routedFixture(t *testing.T) *fixture {
	f := newFixture(t)
	f.srv.routes = []workspace.Route{{Agent: "pi", Route: "terminal"}}
	return f
}

func head(t *testing.T, f *fixture) string {
	h, err := f.db.Head(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func TestContractFixturesAgainstTheServer(t *testing.T) {
	t.Run("01-open", func(t *testing.T) {
		f := routedFixture(t)
		newReplay(t, f, f.dial(true), nil).run("01-open.json", 0)
	})
	t.Run("14-no-offer", func(t *testing.T) {
		f := newFixture(t)
		newReplay(t, f, f.dial(true), nil).run("14-no-offer.json", 0)
	})
	t.Run("15-no-match", func(t *testing.T) {
		f := newFixture(t)
		f.srv = New(Options{})
		c := f.dial(true)
		newReplay(t, f, c, nil).run("15-no-match.json", 0)
		if r := c.call("workspace.open", workspace.Open{Features: []string{}, MaxFrame: 1 << 20}); r.Error == nil || r.Error.Code != -32601 {
			t.Errorf("open without the capability = %s", r.raw)
		}
	})
	t.Run("02-stale-draft", func(t *testing.T) {
		f := newFixture(t)
		f.conversation("c1")
		c := f.open(1 << 20)
		c.call("workspace.command", workspace.Command{CommandID: "seed", Op: "draft.put", ConversationID: "c1", Generation: "g-c1", DraftRev: "1", Text: text("x")}).ok(t, nil)
		newReplay(t, f, c, map[string]string{"g1": "g-c1", "d7": "1", "d8": "2"}).run("02-stale-draft.json", 0)
	})
	t.Run("03-lost-reply", func(t *testing.T) {
		f := newFixture(t)
		f.conversation("c1")
		c := f.open(1 << 20)
		c.call("workspace.command", workspace.Command{CommandID: "seed", Op: "draft.put", ConversationID: "c1", Generation: "g-c1",
			DraftRev: "1", Text: text("Run the timeout test.")}).ok(t, nil)
		ids := map[string]string{"g1": "g-c1", "d8": "2", "p40": head(t, f)}
		// The last frame needs proof from an agent, which nothing records yet.
		newReplay(t, f, c, ids).run("03-lost-reply.json", 6)
	})
	t.Run("04-competing-answers", func(t *testing.T) {
		// Both answers are in flight at once, so the store's writer, not
		// the order on the wire, decides which one owns the request.
		f := newFixture(t)
		f.conversation("c1")
		run, req := seedRequest(t, f, "c1")
		c := f.open(1 << 20)
		answer := func(id, choice string) string {
			return c.send("workspace.command", workspace.Command{CommandID: id, Op: "answer", ConversationID: "c1", Generation: "g-c1",
				RunID: run.ID, RequestID: req.ID, RequestRev: req.Rev, ChoiceID: choice})
		}
		a, b := answer("k3", "allow_once"), answer("k4", "deny")
		var ra, rb workspace.Receipt
		c.await(a).ok(t, &ra)
		c.await(b).ok(t, &rb)
		states := []string{ra.State + "/" + ra.Reason, rb.State + "/" + rb.Reason}
		slices.Sort(states)
		if !slices.Equal(states, []string{"accepted/", "refused/already_claimed"}) || ra.RequestID != req.ID || rb.RequestID != req.ID {
			t.Errorf("answers = %+v and %+v", ra, rb)
		}
	})
	t.Run("11-cursor", func(t *testing.T) {
		f := newFixture(t)
		newReplay(t, f, f.open(1<<20), nil).run("11-cursor.json", 0)
	})
	t.Run("12-epoch", func(t *testing.T) {
		f := routedFixture(t)
		c := f.open(1 << 20)
		other, err := store.Open(context.Background(), storeOptions(t.TempDir()))
		if err != nil {
			t.Fatal(err)
		}
		f.srv.Attach(other)
		t.Cleanup(func() { other.Close() })
		newReplay(t, f, c, nil).run("12-epoch.json", 0)
	})
	t.Run("13-reuse", func(t *testing.T) {
		f := newFixture(t)
		f.conversation("c2")
		run, req := seedRequest(t, f, "c2")
		ids := map[string]string{"g2": "g-c2", "u2": run.ID, "q2": req.ID}
		newReplay(t, f, f.open(1<<20), ids).run("13-reuse.json", 0)
	})
	t.Run("16-page-expired", func(t *testing.T) {
		f := newFixture(t)
		newReplay(t, f, f.open(1<<20), nil).run("16-page-expired.json", 0)
	})
	t.Run("18-mutations", func(t *testing.T) {
		f := routedFixture(t)
		// Read and stop need a message and a run that only an agent makes.
		// A start stays accepted until something launches the agent.
		r := newReplay(t, f, f.open(1<<20), map[string]string{"1": "1"})
		r.differs = map[string]any{"18-mutations.json frame 1.state": "accepted"}
		r.run("18-mutations.json", 4)
	})
	t.Run("18-mutations project mark", func(t *testing.T) {
		// The start gives its project a mark, which the person then changes.
		raw, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "protocol", "v1", "workspace", "fixtures", "18-mutations.json"))
		if err != nil {
			t.Fatal(err)
		}
		var trace struct{ Frames []json.RawMessage }
		if err := json.Unmarshal(raw, &trace); err != nil {
			t.Fatal(err)
		}
		trace.Frames = slices.Concat(trace.Frames[:2], trace.Frames[8:10])
		path := filepath.Join(t.TempDir(), "mark.json")
		out, err := json.Marshal(trace)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, out, 0o600); err != nil {
			t.Fatal(err)
		}
		f := routedFixture(t)
		r := newReplay(t, f, f.open(1<<20), map[string]string{"1": "1"})
		r.differs = map[string]any{path + " frame 1.state": "accepted"}
		r.run(path, 0)
	})
	t.Run("23-refresh", func(t *testing.T) {
		f := newFixture(t)
		f.conversation("c2")
		at := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
		item := &harness.Item{ID: "i13", Seq: 16, At: at, Kind: "assistant", Assistant: &harness.TextBody{Text: "Δabc"}}
		err := f.db.RecordReading(context.Background(), store.Reading{ConversationID: "c2", Feed: "transcript", Identity: "f",
			From: 0, To: 1, Runs: []store.RunUpdate{{Native: "u", Phase: "running", StartedAt: at}},
			Messages: []store.SourceMessage{{Key: "rich13", Author: "agent", RunNative: "u", State: "complete", Item: item, At: at}}})
		if err != nil {
			t.Fatal(err)
		}
		page, err := f.db.History(context.Background(), store.HistoryRequest{ConversationID: "c2", Direction: "before", Limit: 1})
		if err != nil {
			t.Fatal(err)
		}
		m := page.Items[0].(*workspace.Message)
		c := f.open(1 << 20)
		// Only the point read; the event before it is a receiver's input.
		r := newReplay(t, f, c, map[string]string{"rich13": m.ID, "u2": m.RunID, "p84": page.Cursor})
		raw, _ := os.ReadFile(filepath.Join("..", "..", "..", "..", "protocol", "v1", "workspace", "fixtures", "23-refresh.json"))
		var trace struct{ Frames []fixtureFrame }
		json.Unmarshal(raw, &trace)
		trace.Frames = slices.Delete(trace.Frames, 0, 1)
		tmp := filepath.Join(t.TempDir(), "23.json")
		b, _ := json.Marshal(trace)
		os.WriteFile(tmp, b, 0o600)
		r.run(tmp, 0)
	})
}
