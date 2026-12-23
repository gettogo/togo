package rpc

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/gettogo/togo/helper/internal/harness"
)

type answerTransport struct {
	Transport
	write func() error
}

func (a answerTransport) Write(context.Context, []byte) error { return a.write() }

func TestBeforeAnswerWrite(t *testing.T) {
	const method = "test/beforeAnswerWrite"
	env := harness.Env{Endpoint: "test"}
	request := Message{ID: json.RawMessage("7"), Method: method}
	bad, refused, lost := errors.New("bad answer"), errors.New("save failed"), errors.New("transport failed")
	var shape func() error
	RegisterAnswer(method, func(json.RawMessage, map[string]json.RawMessage) (json.RawMessage, error) {
		return json.RawMessage("true"), shape()
	})
	defer func() { answers.Lock(); delete(answers.m, method); answers.Unlock() }()

	for _, tc := range []struct {
		name string
		err  error
		want string
	}{
		{"bad shape", bad, ""},
		{"replaced during shape", ErrNoRequest, ""},
		{"save refused", refused, "begin "},
		{"replaced during save", ErrNoRequest, "begin "},
		{"closed during save", ErrClosed, "begin "},
		{"lost", lost, "begin writing transport"},
		{"sent", nil, "begin writing transport"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := NewRunner()
			var events string
			conn := unstartedConn(answerTransport{write: func() error {
				events += "transport"
				if tc.name == "lost" {
					return lost
				}
				return nil
			}}, Handler{})
			ask := func() string {
				id := r.remember(env.Endpoint, conn, request)
				r.admit(env.Endpoint, "rq-7", id)
				return id
			}
			shape = func() error {
				switch tc.name {
				case "bad shape":
					return bad
				case "replaced during shape":
					ask()
				}
				return nil
			}
			ctx := WithRequestOccurrence(t.Context(), ask())
			ctx = BeforeAnswerWrite(ctx, func() error {
				events += "begin "
				if conn.writeMu.TryLock() {
					conn.writeMu.Unlock()
					t.Fatal("save ran outside the writer lock")
				}
				switch tc.name {
				case "save refused":
					return refused
				case "replaced during save":
					ask()
				case "closed during save":
					close(conn.done)
				}
				return nil
			}, func() { events += "writing " })
			if err := r.Answer(ctx, env, "rq-7", nil); err != tc.err || events != tc.want {
				t.Fatalf("got %q and %v, want %q and %v", events, err, tc.want, tc.err)
			}
		})
	}
}

func TestAnswerCallbacksIgnoreOtherMessages(t *testing.T) {
	w := &replyWriter{}
	c := unstartedConn(w, Handler{})
	ctx := BeforeAnswerWrite(t.Context(), func() error {
		t.Fatal("unrelated message started an answer")
		return nil
	}, func() { t.Fatal("unrelated message wrote an answer") })
	if err := c.Reply(ctx, json.RawMessage("7"), nil, nil); err != nil {
		t.Fatal(err)
	}
	if err := c.Notify(ctx, "other", nil); err != nil || w.count != 2 {
		t.Fatalf("other messages: %d writes, %v", w.count, err)
	}
}
