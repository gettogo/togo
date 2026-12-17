package rpc

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/spec"
)

// The next request can arrive with the same number before the mapper has
// caught up, during construction of the old reply, or before the writer
// has returned. Reuse must neither receive that reply nor be forgotten.
func TestReplyStaysWithItsOccurrence(t *testing.T) {
	env := harness.Env{Endpoint: "test"}
	const method = "test/occurrence"
	request := Message{ID: json.RawMessage("7"), Method: method}
	r := NewRunner()
	writer := &replyWriter{}
	conn := &Conn{t: writer, done: make(chan struct{})}
	newAsk := func() string {
		id := r.remember(env.Endpoint, conn, request)
		r.admit(env.Endpoint, "rq-7", id)
		return id
	}
	var shaping func()
	RegisterAnswer(method, func(json.RawMessage, map[string]json.RawMessage) (json.RawMessage, error) {
		if shaping != nil {
			shaping()
		}
		return json.RawMessage("true"), nil
	})
	defer func() { answers.Lock(); delete(answers.m, method); answers.Unlock() }()
	send := func(marker string) error {
		return r.Answer(WithRequestOccurrence(t.Context(), marker), env, "rq-7", nil)
	}

	old, current := newAsk(), newAsk()
	if old == "" || old == current || send(old) != ErrNoRequest || writer.count != 0 {
		t.Fatal("a reply reached another request before the new item was mapped")
	}
	var next string
	shaping = func() { next = newAsk() }
	if send(current) != ErrNoRequest || writer.count != 0 {
		t.Fatal("a request replaced during reply construction was answered")
	}
	shaping = nil
	writer.during = func() { current = newAsk() }
	if err := send(next); err != nil || writer.count != 1 {
		t.Fatalf("the current request should receive one reply: %v", err)
	}
	writer.during = nil
	if err := send(current); err != nil || writer.count != 2 {
		t.Fatalf("reply cleanup lost the replacement: %v", err)
	}
	if send(current) != ErrNoRequest || writer.count != 2 {
		t.Fatal("answered twice")
	}
}

type replyWriter struct {
	Transport
	count  int
	during func()
}

func (w *replyWriter) Write(context.Context, []byte) error {
	w.count++
	if w.during != nil {
		w.during()
	}
	return nil
}

func TestLateCloseCannotDiscardTheNewConnectionRequest(t *testing.T) {
	r := NewRunner()
	old, current := &Conn{}, &Conn{}
	request := Message{ID: json.RawMessage("7"), Method: "item/tool/requestUserInput"}
	r.remember("endpoint", old, request)
	marker := r.remember("endpoint", current, request)
	r.resolved("endpoint", old, json.RawMessage(`{"requestId":7}`))
	r.dropConn("endpoint", old)
	if p := r.pending["endpoint"]["rq-7"]; p.occurrence != marker || p.conn != current {
		t.Fatal("late resolution or disconnect removed the new request")
	}
	r.resolved("endpoint", current, json.RawMessage(`{"requestId":7}`))
	if len(r.pending["endpoint"]) != 0 {
		t.Fatal("the current resolution failed to close the request")
	}
}

func TestQueuedReplacementInvalidatesBeforeTheMapperCatchesUp(t *testing.T) {
	const method = "item/tool/requestUserInput"
	RegisterAnswer(method, func(json.RawMessage, map[string]json.RawMessage) (json.RawMessage, error) {
		return json.RawMessage("true"), nil
	})
	defer func() { answers.Lock(); delete(answers.m, method); answers.Unlock() }()
	sock := filepath.Join(socketDir(t), "s.sock")
	f := startFake(t, sock)
	env := harness.Env{Endpoint: "unix://" + sock}
	r := NewRunner()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	done := make(chan struct{})
	defer func() { cancel(); <-done }()
	hold := make(chan struct{})
	seen := make(chan string, 4)
	go func() {
		defer close(done)
		r.watchOnce(ctx, "feed", spec.RPC{Method: "bootstrap"}, env, nil, func(rec harness.Record) {
			seen <- rec.RequestOccurrence
			if rec.RequestOccurrence != "" {
				select {
				case <-hold:
				case <-ctx.Done():
				}
			}
		})
	}()
	next := func() string {
		t.Helper()
		select {
		case value := <-seen:
			return value
		case <-ctx.Done():
			t.Fatal("missing feed record")
			return ""
		}
	}
	next() // bootstrap
	const ask = `{"id":7,"method":"item/tool/requestUserInput","params":{}}`
	f.broadcast(ask)
	first := next() // mapper now blocked
	if !r.QuestionPending(env.Endpoint, "rq-7", first) {
		t.Fatal("first request never available")
	}
	pending := func() pendingReq {
		r.mu.Lock()
		defer r.mu.Unlock()
		return r.pending[env.Endpoint]["rq-7"]
	}
	f.broadcast(`{"method":"serverRequest/resolved","params":{"requestId":7}}`)
	for pending().occurrence != "" && ctx.Err() == nil {
		time.Sleep(time.Millisecond)
	}
	if ctx.Err() != nil {
		t.Fatal("resolution waited for mapper")
	}
	f.broadcast(ask)
	for pending().occurrence == "" && ctx.Err() == nil {
		time.Sleep(time.Millisecond)
	}
	replacement := pending().occurrence
	if replacement == "" || replacement == first {
		t.Fatal("replacement waited for mapper")
	}
	if r.Answer(WithRequestOccurrence(ctx, first), env, "rq-7", nil) != ErrNoRequest ||
		r.Answer(ctx, env, "rq-7", nil) != ErrNoRequest {
		t.Fatal("answered before the new request reached the mapper")
	}
	close(hold)
	next() // resolved
	if next() != replacement || !r.QuestionPending(env.Endpoint, "rq-7", replacement) ||
		r.QuestionPending(env.Endpoint, "rq-7", first) {
		t.Fatal("the mapper must receive only the current binding")
	}
}
