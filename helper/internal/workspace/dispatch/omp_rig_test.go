package dispatch

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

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
	held bool // the ask's opening is kept from the engine: no link to wait for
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

// draw shows a recorded screen with a change no recording has.
func (r *ompRig) draw(t *testing.T, name, from, to string) {
	s := r.Term.MustCapture("detect/testdata/omp/" + name + ".txt")
	whole := strings.Join(s.Rows, "\n")
	if strings.Count(whole, from) != 1 {
		t.Errorf("%q is not once on %s", from, name)
	}
	s.Rows = strings.Split(strings.Replace(whole, from, to, 1), "\n")
	r.mu.Lock()
	r.at = name
	r.mu.Unlock()
	r.Term.Open(&enginetest.Dialog{Screen: s})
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
	// From Submit, with a required question left out: an answer of No.
	"v19/ask-flagged BTab": "v19/flag-back", "v19/flag-back Down": "v19/flag-moved", "v19/flag-moved Space": "v19/flag-picked",
	"v19/flag-picked Tab": "v19/flag-submit", "v19/flag-submit BTab": "v19/flag-picked", "v19/flag-picked BTab": "v19/flag-picked",
	"v19/flag-submit Enter": "v19/ask-gone",
	// Under a paragraph, with No checked: an answer of Yes.
	"v19/ask-intro Up": "v19/intro-moved", "v19/intro-moved Space": "v19/intro-picked", "v19/intro-picked Tab": "v19/intro-submit",
	"v19/intro-submit BTab": "v19/intro-picked", "v19/intro-picked BTab": "v19/intro-picked", "v19/intro-submit Enter": "v19/ask-gone",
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
			r.Approvals.CloseGone(a.RequestID, "") // it lived in the old process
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

// newOMPRig shows screen and records call; before runs ahead of both.
func newOMPRig(t *testing.T, env support.Env, id, tty, call, screen string, before ...func(*ompRig)) *ompRig {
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
			r.Approvals.CloseGone(a.RequestID, "")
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
			_, result := ompRecords(t, call)
			r.write(t, result, call, "call_1")
		}
		r.show(next)
		return true
	}
	for _, f := range before {
		f(r)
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
		// The engine links the question to the ask it offers the phone a
		// moment later, which makes it a changed question for an answer: this
		// very request must name that ask.
		if offered && !r.held && (q == nil || !r.linked(t, q.ID)) {
			continue
		}
		if q != nil && can == offered && (q.ResponseMode == "live") == offered {
			return q
		}
	}
	t.Fatalf("no question with offered=%v", offered)
	return nil
}

// linked reports whether the stored request names the ask pending now.
func (r *ompRig) linked(t *testing.T, request string) bool {
	t.Helper()
	open, err := r.db.OpenRequests(t.Context(), r.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, o := range open {
		if o.ID == request {
			return slices.ContainsFunc(r.Pending(), func(a wire.Approval) bool { return a.RequestID == o.Linked })
		}
	}
	return false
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
	t.Logf("%s: %s/%s after keys %q", id, res.State, res.Reason, r.typed())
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
