package opencode

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
)

// The 2.x gauge (context2.go) over the recorded 2.2.5 stream and messages.
// The recorded session's models are not in the model list fixture, so the
// tests replay it as models the list holds.

// asListed renames the recorded session's models to ones in
// testdata/v2/models-limits.json.
func asListed(recs []harness.Record) []harness.Record {
	out := make([]harness.Record, len(recs))
	for i, r := range recs {
		d := bytes.ReplaceAll(r.Data, []byte(`"id":"qwen3.8-27b"`), []byte(`"id":"big-pickle"`))
		d = bytes.ReplaceAll(d, []byte(`"id":"coder-fast"`), []byte(`"id":"iceman-free"`))
		r.Data = bytes.ReplaceAll(d, []byte(`"providerID":"local"`), []byte(`"providerID":"opencode"`))
		out[i] = r
	}
	return out
}

// modelsServer answers the 2.x model list with the fixture while ok, with
// a 500 otherwise, and counts the calls.
func modelsServer(t *testing.T) (env harness.Env, calls *atomic.Int32, ok *atomic.Bool) {
	t.Helper()
	raw, err := os.ReadFile("testdata/v2/models-limits.json")
	if err != nil {
		t.Fatal(err)
	}
	calls, ok = new(atomic.Int32), new(atomic.Bool)
	ok.Store(true)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/model" || r.URL.Query().Get("location[directory]") != "/w" {
			http.NotFound(w, r)
			return
		}
		calls.Add(1)
		if !ok.Load() {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.Write(raw)
	}))
	t.Cleanup(srv.Close)
	return harness.Env{SessionID: "s_oc2", Endpoint: srv.URL, Cwd: "/w"}, calls, ok
}

func newMapper2(t *testing.T, env harness.Env) (*Events2, chan struct{}) {
	t.Helper()
	m, woke := bareMapper2(env)
	// The conversation the tests follow, as a session created names it.
	m.Map(rec2(t, "session.created", map[string]any{"sessionID": "ses_a"}))
	return m, woke
}

func bareMapper2(env harness.Env) (*Events2, chan struct{}) {
	m := NewEvents2(env)
	woke := make(chan struct{}, 8)
	m.Wake(func() { woke <- struct{}{} })
	return m, woke
}

func waitWoken2(t *testing.T, m *Events2, woke chan struct{}) []harness.Op {
	t.Helper()
	select {
	case <-woke:
	case <-time.After(30 * time.Second):
		t.Fatal("the model list read never woke the engine")
	}
	_, ops := m.Woken()
	return ops
}

// rec2 is a 2.x stream record.
func rec2(t *testing.T, typ string, data map[string]any) harness.Record {
	t.Helper()
	b, err := json.Marshal(map[string]any{"id": "evt_" + typ, "created": 1794081600000, "type": typ, "data": data})
	if err != nil {
		t.Fatal(err)
	}
	return harness.Record{Source: "events", At: time.Now(), Data: b}
}

func tokens2(in, out int) map[string]any {
	return map[string]any{"input": in, "output": out, "reasoning": 0, "cache": map[string]any{"read": 0, "write": 0}}
}

// step2 is a step of a session by a model, ended with these tokens.
func step2(t *testing.T, sess, msg, provider, model string, in, out int) []harness.Record {
	t.Helper()
	return []harness.Record{
		rec2(t, "session.step.started", map[string]any{"sessionID": sess, "agent": "build", "assistantMessageID": msg,
			"model": map[string]any{"id": model, "providerID": provider}}),
		rec2(t, "session.step.ended", map[string]any{"sessionID": sess, "assistantMessageID": msg, "tokens": tokens2(in, out)}),
	}
}

func feed2(m *Events2, recs ...harness.Record) (ops []harness.Op) {
	for _, r := range recs {
		_, o := m.Map(r)
		ops = append(ops, o...)
	}
	return ops
}

func pct(t *testing.T, ops []harness.Op) float64 {
	t.Helper()
	p := contextOf(ops)
	if p == nil {
		t.Fatalf("no context percent in %+v", ops)
	}
	return *p
}

func near(t *testing.T, got, want float64) {
	t.Helper()
	if math.Abs(got-want) > 0.05 {
		t.Fatalf("context percent %v, want %.1f", got, want)
	}
}

// pastRecords are the recorded messages as the history feed gives them:
// oldest first, each naming its conversation.
func pastRecords(t *testing.T, conv string) []harness.Record {
	t.Helper()
	raw, err := os.ReadFile("testdata/v2/messages.json")
	if err != nil {
		t.Fatal(err)
	}
	var page struct {
		Data []json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(raw, &page); err != nil {
		t.Fatal(err)
	}
	var out []harness.Record
	for i := len(page.Data) - 1; i >= 0; i-- {
		b, _ := json.Marshal(map[string]any{"type": historyMessage, "conversation": conv, "data": page.Data[i]})
		out = append(out, harness.Record{Source: "events", At: time.Now(), Data: b})
	}
	return out
}

// session.usage.updated carries the session's running total, so only the
// steps count: after the recorded stream the gauge is the last step's
// tokens of the conversation the chat moved to, over big-pickle's window.
func TestContext2FromRecordedStream(t *testing.T) {
	env, calls, _ := modelsServer(t)
	m, woke := bareMapper2(env)
	recs := asListed(recorded2(t))
	// The first step needs the list; the rest is counted as it comes.
	first := -1
	for i, r := range recs {
		if bytes.Contains(r.Data, []byte(`"type":"session.step.ended"`)) {
			first = i
			break
		}
	}
	feed2(m, recs[:first+1]...)
	near(t, pct(t, waitWoken2(t, m, woke)), 100*float64(9073+56)/200000)
	var last *float64
	var all []float64
	for _, r := range recs[first+1:] {
		_, ops := m.Map(r)
		if p := contextOf(ops); p != nil {
			last = p
			all = append(all, *p)
		}
	}
	if last == nil {
		t.Fatal("the rest of the stream gave no percent")
	}
	// The last step.ended of the recorded stream: 15+28+9045 tokens, no
	// model named later than big-pickle; the running totals of
	// session.usage.updated (506+82+9045 ...) would be well above.
	near(t, *last, 100*float64(17+21+9087)/200000)
	if n := calls.Load(); n != 1 {
		t.Errorf("the model list was read %d times, want once for models it holds", n)
	}
	for _, p := range all {
		if p < 4 || p > 5 {
			t.Errorf("percents %v: a step of the recording holds 9,000 to 9,500 tokens of 200,000", all)
		}
	}
}

// After a helper restart the conversation's past gives the gauge, with
// each message's own model; the newest message with output counts, and an
// older one read after it never lowers it.
func TestContext2FromHistory(t *testing.T) {
	env, _, _ := modelsServer(t)
	past := pastRecords(t, "ses_x")
	m, woke := bareMapper2(env)
	feed2(m, past[:2]...)
	waitWoken2(t, m, woke) // the first message: 8653+6+1664 over 200000
	ops := feed2(m, past[2:]...)
	near(t, pct(t, ops), 100*float64(229+6+10240)/200000)

	// Newest first: the older messages are not counted over the newer one.
	m2, woke2 := bareMapper2(env)
	rev := make([]harness.Record, len(past))
	for i, r := range past {
		rev[len(past)-1-i] = r
	}
	feed2(m2, rev...)
	near(t, pct(t, waitWoken2(t, m2, woke2)), 100*float64(229+6+10240)/200000)
}

// The same messages and steps read again count nothing twice.
func TestContext2ReplayCountsOnce(t *testing.T) {
	env, _, _ := modelsServer(t)
	m, woke := bareMapper2(env)
	past := pastRecords(t, "ses_x")
	feed2(m, past...)
	pct(t, waitWoken2(t, m, woke))
	if ops := feed2(m, past...); len(ops) != 0 {
		t.Fatalf("a second read of the past gave %+v", ops)
	}
	step := step2(t, "ses_x", "msg_zz1", "opencode", "big-pickle", 9000, 1000)
	if p := pct(t, feed2(m, step...)); p != 5.0 {
		t.Fatalf("a step of 10000 tokens: %v", p)
	}
	if ops := feed2(m, step...); len(ops) != 0 {
		t.Fatalf("the same step again gave %+v", ops)
	}
	// An older message than the newest counted does not lower it.
	if ops := feed2(m, past[len(past)-1]); len(ops) != 0 {
		t.Fatalf("an older message gave %+v", ops)
	}
}

// A model switch to a model with no window clears the percent; one the
// list does not hold does too; going back brings it back.
func TestContext2ModelSwitch(t *testing.T) {
	env, _, _ := modelsServer(t)
	m, woke := newMapper2(t, env)
	feed2(m, step2(t, "ses_a", "msg_001", "opencode", "big-pickle", 99000, 1000)...)
	near(t, pct(t, waitWoken2(t, m, woke)), 50)
	// Another model with a window: its own.
	near(t, pct(t, feed2(m, step2(t, "ses_a", "msg_002", "opencode", "iceman-free", 99000, 1000)...)), 100*100000.0/1048576)
	// Listed without a window.
	if p := pct(t, feed2(m, step2(t, "ses_a", "msg_003", "opencode", "inkling-2-small-free", 5000, 10)...)); p != harness.ContextUnknown {
		t.Fatalf("a model with no window shows %v", p)
	}
	near(t, pct(t, feed2(m, step2(t, "ses_a", "msg_004", "opencode", "big-pickle", 99000, 1000)...)), 50)
	// Not in the list at all: the read says so after the step.
	if p := pct(t, feed2(m, step2(t, "ses_a", "msg_005", "opencode", "ghost", 5000, 10)...)); p != harness.ContextUnknown {
		t.Fatalf("a model not in the list shows %v", p)
	}
	if p := pct(t, waitWoken2(t, m, woke)); p != harness.ContextUnknown {
		t.Fatalf("the read of a model not in the list shows %v", p)
	}
	if p := pct(t, feed2(m, step2(t, "ses_a", "msg_006", "opencode", "ghost", 6000, 10)...)); p != harness.ContextUnknown {
		t.Fatalf("a model not in the list shows %v at its next step", p)
	}
	// A model selected in between (no step yet) names the next step's.
	feed2(m, rec2(t, "session.model.selected", map[string]any{"sessionID": "ses_a", "model": map[string]any{"id": "big-pickle", "providerID": "opencode"}}))
	end := rec2(t, "session.step.ended", map[string]any{"sessionID": "ses_a", "assistantMessageID": "msg_007", "tokens": tokens2(19000, 1000)})
	near(t, pct(t, feed2(m, end)), 10)
}

// A subagent's steps never count, and nothing counts before the
// conversation is known.
func TestContext2ChildSessionIgnored(t *testing.T) {
	env, _, _ := modelsServer(t)
	m, woke := newMapper2(t, env)
	feed2(m, step2(t, "ses_a", "msg_001", "opencode", "big-pickle", 99000, 1000)...)
	waitWoken2(t, m, woke)
	feed2(m, rec2(t, "session.created", map[string]any{"sessionID": "ses_kid", "parentID": "ses_a", "title": "Look"}))
	if ops := feed2(m, step2(t, "ses_kid", "msg_002", "opencode", "big-pickle", 150000, 100)...); len(ops) != 0 {
		t.Fatalf("a subagent's step gave %+v", ops)
	}
	m.mu.Lock()
	used := m.ctx.used
	m.mu.Unlock()
	if used != 100000 {
		t.Fatalf("the count is %d after a subagent's step", used)
	}
	// The subagent's step.started must not name the main model either.
	if ops := feed2(m, rec2(t, "session.step.ended", map[string]any{"sessionID": "ses_a", "assistantMessageID": "msg_003", "tokens": tokens2(40000, 0)})); len(ops) != 0 {
		t.Fatalf("a step with no output gave %+v", ops)
	}
}

// Another conversation starts from nothing, even with older message ids.
func TestContext2ResetsOnAnotherConversation(t *testing.T) {
	env, _, _ := modelsServer(t)
	m, woke := newMapper2(t, env)
	feed2(m, step2(t, "ses_a", "msg_900", "opencode", "big-pickle", 99000, 1000)...)
	waitWoken2(t, m, woke)
	feed2(m, rec2(t, "session.inbox.enqueued", map[string]any{"sessionID": "ses_b", "inboxID": "inb_1",
		"item": map[string]any{"type": "user", "payload": map[string]any{"text": "hi"}}}))
	m.mu.Lock()
	used, id := m.ctx.used, m.ctx.id
	m.mu.Unlock()
	if used != 0 || id != "" {
		t.Fatalf("the last conversation's count stayed: %d %q", used, id)
	}
	near(t, pct(t, feed2(m, step2(t, "ses_b", "msg_100", "opencode", "big-pickle", 19000, 1000)...)), 10)
}

// Three reads of the list that fail in a row make the gauge wait; after
// the pause the next step reads it again.
func TestContext2ListFailsThenWaits(t *testing.T) {
	env, calls, ok := modelsServer(t)
	ok.Store(false)
	m, woke := newMapper2(t, env)
	for i := 0; i < providersTries; i++ {
		if ops := feed2(m, step2(t, "ses_a", fmt.Sprintf("msg_%03d", i), "opencode", "big-pickle", 99000, 1000)...); len(ops) != 0 {
			t.Fatalf("a percent with no window: %+v", ops)
		}
		waitWoken2(t, m, woke)
	}
	feed2(m, step2(t, "ses_a", "msg_010", "opencode", "big-pickle", 99000, 1000)...)
	m.mu.Lock()
	asking, fails := m.ctx.asking, m.ctx.fails
	m.ctx.retryAt = time.Now().Add(-time.Second) // the pause has passed
	m.mu.Unlock()
	if asking || fails != providersTries || calls.Load() != providersTries {
		t.Fatalf("after %d failures: asking %v, fails %d, reads %d", providersTries, asking, fails, calls.Load())
	}
	ok.Store(true)
	feed2(m, step2(t, "ses_a", "msg_011", "opencode", "big-pickle", 99000, 1000)...)
	near(t, pct(t, waitWoken2(t, m, woke)), 50)
}

// One item of the list that cannot be read is dropped; a window given as a
// fraction is cut, a missing or absurd one means none.
func TestParseWindows2Lenient(t *testing.T) {
	b, err := os.ReadFile("testdata/v2/models-limits.json")
	if err != nil {
		t.Fatal(err)
	}
	w, err := parseWindows2(b)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]int64{
		"opencode/big-pickle":           200000,
		"opencode/iceman-free":          1048576,
		"opencode/inkling-2-small-free": 0,
		"opencode/inkling-2-large-free": 262144,
		"opencode/odd-limit-free":       0,
	}
	if len(w) != len(want) {
		t.Errorf("windows %v", w)
	}
	for k, v := range want {
		if w[k] != v {
			t.Errorf("%s: window %d, want %d", k, w[k], v)
		}
	}
	if _, err := parseWindows2([]byte(`{"data": 3}`)); err == nil {
		t.Error("a list that is not a list was accepted")
	}
}

// A message whose tokens cannot be read still maps; it counts nothing.
func TestContext2BadTokensKeepTheEvent(t *testing.T) {
	env, _, _ := modelsServer(t)
	m, _ := newMapper2(t, env)
	r := rec2(t, "session.step.ended", map[string]any{"sessionID": "ses_a", "assistantMessageID": "msg_1", "tokens": "many"})
	if ops := feed2(m, r); len(ops) != 0 {
		t.Fatalf("%+v", ops)
	}
}

// A model selected while a step runs does not take the step: the step
// counts against the model it started with.
func TestContext2ModelSelectedMidStep(t *testing.T) {
	env, _, _ := modelsServer(t)
	m, woke := newMapper2(t, env)
	start := step2(t, "ses_a", "msg_001", "opencode", "big-pickle", 99000, 1000)
	feed2(m, start[0])
	feed2(m, rec2(t, "session.model.selected", map[string]any{"sessionID": "ses_a", "model": map[string]any{"id": "iceman-free", "providerID": "opencode"}}))
	feed2(m, start[1])
	near(t, pct(t, waitWoken2(t, m, woke)), 50) // big-pickle's 200000, not iceman-free's 1048576
}

// A past message whose model cannot be read still shows its text and
// counts nothing.
func TestContext2BadModelKeepsTheMessage(t *testing.T) {
	env, _, _ := modelsServer(t)
	m, _ := bareMapper2(env)
	msg := `{"id":"msg_1","type":"assistant","model":7,"tokens":{"input":10,"output":5},"time":{"created":1794686485970,"completed":1794686486970},"content":[{"type":"text","text":"Still here"}]}`
	b, _ := json.Marshal(map[string]any{"type": historyMessage, "conversation": "ses_x", "data": json.RawMessage(msg)})
	items, ops := m.Map(harness.Record{Source: "events", At: time.Now(), Data: b})
	// The message opens a turn of its own, which the text is in.
	if len(items) != 2 || items[0].Turn == nil || items[1].Assistant == nil || items[1].Assistant.Text != "Still here" || len(ops) != 0 {
		t.Fatalf("items %+v, ops %+v", items, ops)
	}
}
