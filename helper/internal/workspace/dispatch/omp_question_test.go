package dispatch

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/approval"
	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/e2e/support"
	"github.com/gettogo/togo/helper/internal/harness/engine"
	"github.com/gettogo/togo/helper/internal/harness/enginetest"
	"github.com/gettogo/togo/helper/internal/harness/sessiongen"
	"github.com/gettogo/togo/helper/internal/session"
	"github.com/gettogo/togo/helper/internal/wire"
	"github.com/gettogo/togo/helper/internal/wire/workspace"
	"github.com/gettogo/togo/helper/internal/workspace/store"
	"github.com/gettogo/togo/helper/internal/workspace/terminal"
)

// These tests answer OMP 19.8.4's one-question form through the real
// engine, approval store and workspace, over the session records and the
// screens recorded from it.

type ompRig struct {
	*enginetest.Rig
	eng  atomic.Pointer[engine.Engine] // the running one, once it serves
	opts store.Options
	cwd  string
	db   *store.Store
	term *terminal.Terminal
	svc  *Service
	file string
	conv string

	mu   sync.Mutex
	at   string // the recorded screen shown
	keys []string
	// react runs before a key takes effect; true drops the key's effect.
	react func(key string) bool
}

// ompRecords is the recorded session: a prompt, the ask and its result,
// for the forms "one", "yes" and "intro".
func ompRecords(t *testing.T, call string) (ask, result []byte) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "harness", "adapters", "omp", "testdata", "ask-one-19.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range bytes.Split(b, []byte("\n")) {
		switch {
		case bytes.Contains(l, []byte(`"type":"toolCall","id":"call_`+call+`"`)):
			ask = l
		case bytes.Contains(l, []byte(`"toolCallId":"call_`+call+`"`)):
			result = l
		}
	}
	if ask == nil || result == nil {
		t.Fatal("no recorded call " + call)
	}
	return ask, result
}

// write appends a recorded entry as OMP writes it now, under call id.
func (r *ompRig) write(t *testing.T, entry []byte, call, id string) {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(bytes.ReplaceAll(entry, []byte("call_"+call), []byte(id)), &m); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	m["id"], m["timestamp"] = rand.Text()[:8], now.Format("2006-01-02T15:04:05.000Z")
	m["message"].(map[string]any)["timestamp"] = now.UnixMilli()
	b, _ := json.Marshal(m)
	f, err := os.OpenFile(r.file, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.Write(append(b, '\n')); err != nil {
		t.Fatal(err)
	}
}

func (r *ompRig) show(name string) {
	r.mu.Lock()
	r.at = name
	r.mu.Unlock()
	r.Term.Open(&enginetest.Dialog{Screen: r.Term.MustCapture("detect/testdata/omp/" + name + ".txt")})
}

func (r *ompRig) typed() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.keys)
}

// ompSteps is what 19.8.4 drew after each key of an answer of Green.
var ompSteps = map[string]string{
	"v19/ask-open Down": "v19/ask-moved", "v19/ask-moved Space": "v19/ask-picked", "v19/ask-picked Tab": "v19/ask-submit",
	"v19/ask-submit BTab": "v19/ask-picked", "v19/ask-picked BTab": "v19/ask-picked", "v19/ask-submit Enter": "v19/ask-gone",
	"v19/ask-moved Up": "v19/ask-open",
}

// workspace opens the record and the reader that writes it, as a helper
// does when it starts.
func (r *ompRig) workspace(t *testing.T) {
	t.Helper()
	db, err := store.Open(t.Context(), r.opts)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Recover(t.Context()); err != nil {
		t.Fatal(err)
	}
	r.db = db
	r.term = terminal.New(terminal.Options{
		WorkspaceAction: Serves, Tick: 50 * time.Millisecond,
		Waiting: func(s string) (engine.Waiting, bool) {
			if e := r.eng.Load(); e != nil {
				return e.Waiting(s)
			}
			return engine.Waiting{}, false
		},
		Describe: func(ctx context.Context, s string) (harness.Descriptor, error) {
			if e := r.eng.Load(); e != nil {
				return e.Describe(ctx, s)
			}
			return harness.Descriptor{}, errors.New("not served yet")
		},
		Resolve: func(_ context.Context, s string) (session.Session, error) {
			return session.Session{ID: s, Name: s, Agent: "omp", Cwd: r.cwd, Status: "running", Managed: true}, nil
		},
		Incarnation: func(context.Context, string) (terminal.Incarnation, error) { return answerProcess, nil },
		SourceEnd:   func(ctx context.Context, s string) error { _, err := r.eng.Load().SourceEnd(ctx, s); return err },
	})
	r.term.Attach(db)
	term := r.term
	t.Cleanup(func() { term.Close(); db.Close() })
}

// restart is the helper going away and coming back over the same files.
func (r *ompRig) restart(t *testing.T) {
	t.Helper()
	r.svc.Close()
	r.eng.Store(nil)
	for _, a := range r.Pending() {
		if a.Source == wire.SourceAsk {
			r.Approvals.CloseGone(a.RequestID) // it lived in the old process
		}
	}
	r.Stop()
	r.term.Close()
	r.db.Close()
	r.workspace(t)
	r.Opt.Observer = r.term
	r.Start()
	r.eng.Store(r.Engine)
	r.serve(t)
}

func newOMPRig(t *testing.T, env support.Env, id, tty, call, screen string) *ompRig {
	t.Helper()
	l, err := sessiongen.Write(env.Home, &sessiongen.OMP{TTY: strings.TrimPrefix(tty, "/dev/")}, sessiongen.Script{Seed: int64(tty[len(tty)-1]), Start: env.Start, Cwd: env.Cwd,
		Turns: []sessiongen.Turn{{Say: 10}}})
	if err != nil {
		t.Fatal(err)
	}
	r := &ompRig{file: l.Main(), cwd: env.Cwd, opts: store.Options{Dir: t.TempDir(), HostID: "h", Now: time.Now, NewID: rand.Text}}
	r.workspace(t)
	r.Rig = env.RigWith(t, enginetest.Options{ID: id, TTY: tty, Agent: "omp", Version: "omp/19.8.4", Observer: r.term})
	r.eng.Store(r.Engine)
	t.Cleanup(func() {
		for _, a := range r.Pending() {
			r.Approvals.CloseGone(a.RequestID)
		}
	})
	support.SettleUntil(r.Rig, 1)
	r.Term.OnKey = func(_ *enginetest.Dialog, key string, _ bool) bool {
		r.mu.Lock()
		r.keys = append(r.keys, key)
		at, react := r.at, r.react
		r.mu.Unlock()
		if react != nil && react(key) {
			return true
		}
		next, ok := ompSteps[at+" "+key]
		if !ok {
			t.Errorf("%s at %s was never recorded", key, at)
			return true
		}
		if next == "v19/ask-gone" {
			_, result := ompRecords(t, "one")
			r.write(t, result, "one", "call_1")
		}
		r.show(next)
		return true
	}
	r.show(screen)
	ask, _ := ompRecords(t, call)
	r.write(t, ask, call, "call_1")
	r.serve(t)
	return r
}

// serve starts the workspace's service, as a helper does.
func (r *ompRig) serve(t *testing.T) {
	t.Helper()
	r.svc = Start(t.Context(), r.db, r.Engine, TerminalBinder{Terminal: r.term}, r.term)
	r.svc.SetAnswers(r.Approvals, r.Engine)
	t.Cleanup(r.svc.Close)
}

// request waits for the open question as a client that takes forms sees it.
func (r *ompRig) request(t *testing.T, offered bool) *workspace.Request {
	t.Helper()
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if err := r.term.Flush(t.Context()); err != nil {
			t.Fatal(err)
		}
		page, err := r.db.Snapshot(t.Context(), store.SnapshotRequest{Forms: true})
		if err != nil {
			t.Fatal(err)
		}
		var q *workspace.Request
		can := false
		for _, it := range page.Items {
			switch x := it.(type) {
			case *workspace.Request:
				if x.State == "open" {
					q = x
				}
			case *workspace.Conversation:
				can = can || slices.Contains(x.Actions, "answer")
			}
		}
		if q != nil && can == offered && (q.ResponseMode == "live") == offered {
			return q
		}
	}
	t.Fatalf("no question with offered=%v", offered)
	return nil
}

func ompAnswer(q *workspace.Request, field, option string) store.Answer {
	in := store.Answer{ConversationID: q.ConversationID, Generation: q.Generation, RunID: q.RunID, RequestID: q.ID, RequestRev: q.Rev}
	if q.Form == nil {
		in.ChoiceID = option
	} else {
		in.Answers = &[]workspace.FieldAnswer{{QuestionID: field, OptionIDs: []string{option}}}
	}
	return in
}

func (r *ompRig) submit(t *testing.T, id string, in store.Answer) workspace.Receipt {
	t.Helper()
	if _, err := r.svc.Command(t.Context(), "owner", id, in); err != nil {
		t.Fatal(err)
	}
	res, err := r.db.ReadReceipt(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func (r *ompRig) wantKeys(t *testing.T, want ...string) {
	t.Helper()
	if got := r.typed(); !slices.Equal(got, want) {
		t.Fatalf("keys %q, want %q", got, want)
	}
}

const ompTTY = enginetest.TTY

func oneOMP(t *testing.T, call, screen string) *ompRig {
	return newOMPRig(t, support.NewEnv(t, 10*time.Minute), enginetest.NewID(), ompTTY, call, screen)
}

// The question is offered, its choice typed step by step, submitted once,
// and settled by OMP's own record of the answer. That record cannot tell
// a choice from the same word typed into Other, so it names no choice.
func TestAnOMPQuestionIsAnsweredWithKeys(t *testing.T) {
	r := oneOMP(t, "one", "v19/ask-open")
	q := r.request(t, true)
	in := ompAnswer(q, "color", "Green")
	if got := r.submit(t, "k1", in); got.State != "accepted" && got.State != "settled" {
		t.Fatalf("receipt %+v", got)
	}
	r.wantKeys(t, "Down", "Space", "Tab", "BTab", "BTab", "Tab", "Enter")
	var got workspace.Receipt
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline) && got.State != "settled"; time.Sleep(20 * time.Millisecond) {
		got, _ = r.db.ReadReceipt(t.Context(), "k1")
	}
	wantState(t, got, "settled", "closed_unknown")
	r.submit(t, "k1", in)
	if n := len(r.typed()); n != 7 {
		t.Fatalf("the same command typed again: %d keys", n)
	}
}

// Words, no answer, and an old revision type nothing.
func TestAnOMPQuestionTakesOnlyOneOfItsChoices(t *testing.T) {
	r := oneOMP(t, "one", "v19/ask-open")
	q := r.request(t, true)
	words := ompAnswer(q, "color", "")
	words.Answers = &[]workspace.FieldAnswer{{QuestionID: "color", Text: "Teal"}}
	none := words
	none.Answers = &[]workspace.FieldAnswer{}
	old := ompAnswer(q, "color", "Green")
	old.RequestRev = "0"
	for id, in := range map[string]store.Answer{"words": words, "none": none, "old": old} {
		if got := r.submit(t, id, in); got.State != "refused" || got.Reason == "" {
			t.Fatalf("%s: %+v", id, got)
		}
	}
	r.wantKeys(t)
}

// The dialog is another one before the first key: nothing is typed, and
// the answer says so.
func TestAnotherOMPDialogBeforeTheFirstKey(t *testing.T) {
	for name, screen := range map[string]string{
		"another question":           "v19/ask-yes-no",
		"the same beside a field":    "real-form-open",
		"a shell command's approval": "v19/bash-cwd",
		"no dialog":                  "v19/ask-gone",
	} {
		t.Run(name, func(t *testing.T) {
			r := oneOMP(t, "one", "v19/ask-open")
			in := ompAnswer(r.request(t, true), "color", "Green")
			r.svc.beforeCall = func() { r.show(screen) }
			if got := r.submit(t, "k1", in); got.State != "withdrawn" || got.Reason == "" {
				t.Fatalf("receipt %+v", got)
			}
			r.wantKeys(t)
		})
	}
}

// A dialog that says more than the record: the person never saw it.
func TestAnOMPDialogWithMoreThanItsRecordGetsNoKey(t *testing.T) {
	r := oneOMP(t, "intro", "v19/ask-intro")
	in := ompAnswer(r.request(t, true), "ok", "Yes, delete it")
	if got := r.submit(t, "k1", in); got.State != "withdrawn" || got.Reason == "" {
		t.Fatalf("receipt %+v", got)
	}
	r.wantKeys(t)
}

// The dialog is replaced after the first key: no further key goes, and
// the answer is in doubt for the workspace and the phone alike.
func TestAnOMPDialogReplacedBetweenTwoKeys(t *testing.T) {
	r := oneOMP(t, "one", "v19/ask-open")
	in := ompAnswer(r.request(t, true), "color", "Green")
	r.react = func(string) bool { r.show("v19/ask-yes-no"); return true }
	wantState(t, r.submit(t, "k1", in), "uncertain", "delivery_unknown")
	r.wantKeys(t, "Down")
	wantState(t, r.submit(t, "k2", in), "refused", approval.TypedInDoubt)
	if res, err := r.Act("answer", "ask-call_1", map[string]any{"answers": map[string]any{"color": []string{"Red"}}}); err != nil || res.Result != harness.ResultFailed {
		t.Fatalf("the phone's answer %+v %v", res, err)
	}
	r.wantKeys(t, "Down")
}

// OMP asks the very same again before the answer goes: the first ask is
// closed in its record, so its answer does not reach the second.
func TestTheSameOMPQuestionAskedAgain(t *testing.T) {
	r := oneOMP(t, "one", "v19/ask-open")
	first := ompAnswer(r.request(t, true), "color", "Green")
	r.svc.beforeCall = func() {
		ask, result := ompRecords(t, "one")
		r.write(t, result, "one", "call_1")
		r.write(t, ask, "one", "call_2")
		for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
			if w, _ := r.Engine.Waiting(r.ID); len(w.Requests) == 1 && w.Requests[0].ID == "ask-call_2" {
				return
			}
		}
		t.Error("the second ask was not read")
	}
	if got := r.submit(t, "k1", first); got.State == "accepted" || got.State == "applied" {
		t.Fatalf("receipt %+v", got)
	}
	r.svc.beforeCall = nil
	if got := r.submit(t, "k2", first); got.State != "refused" {
		t.Fatalf("a late answer to the first %+v", got)
	}
	r.wantKeys(t)
}

// Two OMP sessions in one folder show the same question: the keys go to
// the one answered.
func TestTwoOMPSessionsInOneFolder(t *testing.T) {
	env := support.NewEnv(t, 10*time.Minute)
	other := newOMPRig(t, env, enginetest.NewID(), "/dev/ttys043", "one", "v19/ask-open")
	other.request(t, true)
	mine := newOMPRig(t, env, enginetest.NewID(), ompTTY, "one", "v19/ask-open")
	in := ompAnswer(mine.request(t, true), "color", "Green")
	mine.submit(t, "k1", in)
	if n := len(mine.typed()); n != 7 {
		t.Fatalf("%d keys", n)
	}
	other.wantKeys(t)
	if q := other.request(t, true); q.State != "open" {
		t.Fatal("the other session's question closed")
	}
}

// The helper restarts between the offer and the answer: the request is
// still that question and is answered once.
func TestAnOMPAnswerAfterARestart(t *testing.T) {
	r := oneOMP(t, "one", "v19/ask-open")
	in := ompAnswer(r.request(t, true), "color", "Green")
	r.restart(t)
	again := r.request(t, true)
	if again.ID != in.RequestID {
		t.Fatal("the question became another request")
	}
	in.RequestRev = again.Rev
	if got := r.submit(t, "k1", in); got.State != "accepted" && got.State != "settled" {
		t.Fatalf("receipt %+v", got)
	}
	r.wantKeys(t, "Down", "Space", "Tab", "BTab", "BTab", "Tab", "Enter")
}

// The helper dies after the first key: the answer stays uncertain, and
// the restarted one types nothing more for that question.
func TestAHelperKilledWhileAnsweringOMP(t *testing.T) {
	r := oneOMP(t, "one", "v19/ask-open")
	in := ompAnswer(r.request(t, true), "color", "Green")
	r.react = func(string) bool { runtime.Goexit(); return true }
	done := make(chan struct{})
	go func() {
		defer close(done)
		r.svc.Command(context.Background(), "owner", "k1", in)
	}()
	<-done
	r.restart(t)
	res, err := r.db.ReadReceipt(t.Context(), "k1")
	if err != nil {
		t.Fatal(err)
	}
	wantState(t, res, "uncertain", "delivery_unknown")
	if got := r.submit(t, "k2", in); got.State != "refused" {
		t.Fatalf("a second answer %+v", got)
	}
	r.wantKeys(t, "Down")
}
