package engine

import (
	"context"
	"encoding/json"
	"io"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/approval"
	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/adapters/codex"
	"github.com/gettogo/togo/helper/internal/harness/source/rpc"
	"github.com/gettogo/togo/helper/internal/panelock"
	"github.com/gettogo/togo/helper/internal/session"
)

// The real RPC runner can finish its handshake. The server gets the
// reply but the helper may die before the transport returns.
type codexReplyWire struct {
	frames    chan []byte
	closed    chan struct{}
	replies   []rpc.Message
	interrupt bool
}

func (w *codexReplyWire) Close() error {
	close(w.closed)
	return nil
}

func (w *codexReplyWire) Read(ctx context.Context) ([]byte, error) {
	select {
	case b := <-w.frames:
		return b, nil
	case <-w.closed:
		return nil, io.EOF
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (w *codexReplyWire) Write(_ context.Context, b []byte) error {
	var m rpc.Message
	if err := json.Unmarshal(b, &m); err != nil {
		return err
	}
	if m.IsRequest() {
		w.frames <- []byte(`{"id":` + string(m.ID) + `,"result":{}}`)
	} else if m.IsResponse() {
		w.replies = append(w.replies, m)
		if w.interrupt {
			runtime.Goexit()
		}
	}
	return nil
}

type codexReplyRig struct {
	*memoryRig
	ap     *approval.Store
	wire   *codexReplyWire
	record func(string) harness.Item
	stop   func()
}

// Keep this test serial: it supplies the transport of the registered runner.
func newCodexReplyRig(t *testing.T, path string, interrupt bool) *codexReplyRig {
	t.Helper()
	ap := approval.New(approval.Config{Tmux: quietTmux{}, Pub: quietPub{}, Path: path})
	e := New(Config{Approvals: ap, Marker: &fakeMarker{}})
	ctx, cancel := context.WithCancel(t.Context())
	s := newSess(ctx, cancel, e, session.Session{ID: "s_codexreply"})
	s.ad, s.gateOK = e.adapters["codex"], true
	s.mission = newMission(s.missionCaps())
	s.env = harness.Env{SessionID: s.id, Endpoint: "test:codexreply"}
	s.once.Do(func() {}) // the watch below supplies the feed
	e.sessions[s.id] = s
	wire := &codexReplyWire{frames: make(chan []byte, 8), closed: make(chan struct{}), interrupt: interrupt}
	old := rpc.Default.Dial
	rpc.Default.Dial = func(context.Context, string) (rpc.Transport, error) { return wire, nil }
	records := make(chan harness.Record, 8)
	done := make(chan struct{})
	go func() {
		defer close(done)
		spec := harness.SourceSpec{Name: "appserver", Raw: json.RawMessage(`{"method":"bootstrap"}`)}
		_ = rpc.Default.Watch(ctx, spec, s.env, func(rec harness.Record) { records <- rec })
	}()
	r := &codexReplyRig{memoryRig: &memoryRig{e: e, s: s, id: s.id}, ap: ap, wire: wire}
	r.stop = sync.OnceFunc(func() {
		cancel()
		<-done
		rpc.Default.Dial = old
		e.Stop()
	})
	t.Cleanup(r.stop)
	app := codex.NewAppServer(s.env)
	r.record = func(frame string) harness.Item {
		t.Helper()
		wire.frames <- []byte(frame)
		timeout := time.After(10 * time.Second)
		for {
			select {
			case rec := <-records:
				items, _ := app.Map(rec)
				for _, it := range items {
					if it.Question != nil {
						r.publish(it)
						return it
					}
				}
			case <-timeout:
				t.Fatal("no Codex question record")
			}
		}
	}
	return r
}

func (r *codexReplyRig) read(t *testing.T) Question {
	t.Helper()
	ctx, release, err := panelock.AcquireAnswers(t.Context(), r.id)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	q, ok := r.e.QuestionAt(ctx, r.id, r.target)
	if !ok || !q.Open || q.Answered || q.Print == "" {
		t.Fatal("workspace lost the open Codex question")
	}
	return q
}

func TestInterruptedCodexReplyBlocksBothAnswerPaths(t *testing.T) {
	ask := func(id, item string) string {
		return `{"id":` + id + `,"method":"item/tool/requestUserInput","params":{"threadId":"thr","turnId":"turn","itemId":"` + item + `","questions":[{"id":"a","question":"Where?"}]}}`
	}
	for _, from := range []string{"phone", "workspace"} {
		t.Run(from, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "approvals.json")
			first := newCodexReplyRig(t, path, true)
			before := first.record(ask("7", "ask"))
			first.target = before.ID
			q := first.read(t)
			if q.FormAdapter != "codex" || q.InDoubt {
				t.Fatal("expected a live Codex form")
			}
			ctx := t.Context()
			if from == "workspace" {
				ctx = WithQuestion(WithoutKeys(ctx), q.Print)
			}
			req := harness.ActionRequest{Session: first.id, Action: harness.ActionAnswer, Target: first.target,
				Args: map[string]json.RawMessage{"answers": json.RawMessage(`{"a":["y"]}`)}}
			done := make(chan struct{})
			go func() {
				defer close(done)
				res, err := first.e.Act(ctx, req)
				t.Errorf("the interrupted reply returned %+v, %v", res, err)
			}()
			select {
			case <-done:
			case <-time.After(10 * time.Second):
				t.Fatal("the first reply stalled")
			}
			if got := first.wire.replies; len(got) != 1 || string(got[0].ID) != "7" || string(got[0].Result) != `{"answers":{"a":{"answers":["y"]}}}` {
				t.Fatalf("first reply: %+v", got)
			}
			first.stop()

			// No Flush: the mark must have made it to disk before Write.
			second := newCodexReplyRig(t, path, false)
			defer second.ap.Flush()
			after := second.record(ask("91", "ask"))
			second.target, req.Target = after.ID, after.ID
			if before.ID == after.ID || before.At.Equal(after.At) || before.Question.Occurrence == after.Question.Occurrence {
				t.Fatal("did not exercise a fresh RPC request")
			}
			restored := second.read(t)
			if !restored.InDoubt {
				t.Fatal("the workspace lost the earlier reply")
			}
			for _, retry := range []context.Context{t.Context(), WithQuestion(WithoutKeys(t.Context()), restored.Print)} {
				if res, err := second.e.Act(retry, req); err != nil || res.Reason != harness.ReasonDoubt || len(second.wire.replies) != 0 {
					t.Fatalf("retry after restart: %+v, %v", res, err)
				}
			}
			second.record(`{"method":"serverRequest/resolved","params":{"requestId":91}}`)
			if second.ap.QuestionInDoubt(second.id, questionIdentity(before)) {
				t.Fatal("the server resolution left the reply in doubt")
			}
			second.target = second.record(ask("91", "another")).ID
			applied(t, second.answer(t))
			if len(second.wire.replies) != 1 {
				t.Fatal("a new ask reusing the number did not get exactly one reply")
			}
		})
	}
}
