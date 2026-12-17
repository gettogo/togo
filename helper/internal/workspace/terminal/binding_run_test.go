package terminal

import (
	"context"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/engine"
	"github.com/gettogo/togo/helper/internal/session"
	"github.com/gettogo/togo/helper/internal/workspace/store"
)

// The binding names the same run as active as the store does: the agent's
// own, however much later a request was kept on a run made up for it.
func TestTheBindingNamesTheAgentsOwnRun(t *testing.T) {
	at := func(s int64) time.Time { return time.Unix(s, 0) }
	made := store.MadeUpRun("q1")
	for _, c := range []struct {
		name string
		runs []store.RunUpdate
		want string
	}{
		{"own and made up", []store.RunUpdate{{Native: "turn-1", StartedAt: at(1)}, {Native: made, StartedAt: at(9)}}, "turn-1"},
		{"only made up", []store.RunUpdate{{Native: made, StartedAt: at(9)}}, made},
		{"own ended", []store.RunUpdate{{Native: "turn-1", StartedAt: at(1), EndedAt: at(2)}, {Native: made, StartedAt: at(9)}}, made},
		{"two own", []store.RunUpdate{{Native: "turn-1", StartedAt: at(1)}, {Native: "turn-2", StartedAt: at(3)}, {Native: made, StartedAt: at(9)}}, "turn-2"},
		{"none", nil, ""},
	} {
		// Maps are walked in any order: each case is looked at many times.
		for range 50 {
			v := newConv("c1", "s1", "pi", "feed")
			for _, u := range c.runs {
				v.runs[u.Native] = &runEntry{u: u}
			}
			if got := (&Terminal{}).bindingOf(v).ActiveRun; got != c.want {
				t.Fatalf("%s: active %q, want %q", c.name, got, c.want)
			}
		}
	}
}

// A question left open on a made up run by a helper that stopped, and a
// newer turn of the agent: after the restart the binding and the store
// name the same run, so a stop reaches the agent instead of being told
// that the run has ended.
func TestAStopAfterARestartReachesTheAgentsOwnRun(t *testing.T) {
	dir := t.TempDir()
	l := &live{ok: true}
	opt := Options{Waiting: l.waiting, Sessions: func(context.Context) ([]string, error) { return []string{"s1"}, nil }}
	l.set(true, engine.Waiting{Session: "s1", Conversation: "c", Named: true, Requests: []engine.WaitingRequest{{ID: "q1", Item: question("q1", "missing")}}})
	at := t0.Add(time.Minute)
	run := harness.Item{ID: "t2", TurnID: "t2", Kind: harness.KindTurn, At: at, Turn: &harness.TurnBody{State: harness.StateRunning, Started: at}}
	pub := engine.Published{Session: "s1", Adapter: "codex", Conversation: "c", Named: true, Mapped: true, History: engine.HistoryComplete}
	for i := 0; i < 2; i++ {
		r := newRig(t, dir, opt)
		r.session("s1", "codex", "/p", 10)
		r.term.Published(pub)
		r.term.SessionChanged(session.Session{ID: "s1", Name: "s1", Agent: "codex", Cwd: "/p", Status: "running", Managed: true})
		r.flush()
		if i == 0 {
			pub.Items = []harness.Item{run}
			r.term.Published(pub)
			r.flush()
		}
		st := read(t, r.st)
		if len(openIn(st)) != 1 || len(st.convs) != 1 {
			r.close()
			t.Fatal("setup")
		}
		for id, c := range st.convs {
			b, err := r.term.Bind(t.Context(), id)
			if err != nil {
				t.Fatal(err)
			}
			u := st.runs[c.ActiveRunID]
			if u == nil || u.Phase != "running" {
				r.close()
				t.Fatalf("pass %d active real turn missing", i)
			}
			if b.ActiveRun != "t2" {
				got, _, err := r.st.Admit(t.Context(), "phone", "stop2", store.Stop{ConversationID: id, Generation: c.Generation, RunID: u.ID, RunRev: u.Rev}, store.Admission{RunNative: b.ActiveRun, LiveStop: true})
				t.Errorf("pass %d, store running, binding=%q stop=%s/%s err=%v", i, b.ActiveRun, got.State, got.Reason, err)
			}
		}
		r.close()
	}
}

// The same right after an answer was acknowledged, before the worker has
// taken in that the question is gone.
func TestAStopRightAfterAnAnswerReachesTheAgentsOwnRun(t *testing.T) {
	dir := t.TempDir()
	l := &live{ok: true}
	opt := Options{Describe: describe("codex", false), Waiting: l.waiting, Sessions: func(context.Context) ([]string, error) { return []string{"s1"}, nil }}
	l.set(true, engine.Waiting{Session: "s1", Conversation: "c", Named: true})
	at := t0.Add(-time.Minute)
	run := harness.Item{ID: "t2", TurnID: "t2", Kind: harness.KindTurn, At: at, Turn: &harness.TurnBody{State: harness.StateRunning, Started: at}}
	pub := engine.Published{Session: "s1", Adapter: "codex", Conversation: "c", Named: true, Mapped: true, History: engine.HistoryComplete}
	for i := 0; i < 1; i++ {
		r := newRig(t, dir, opt)
		r.session("s1", "codex", "/p", 10)
		pub.Items = []harness.Item{run}
		r.term.Published(pub)
		r.term.SessionChanged(session.Session{ID: "s1", Name: "s1", Agent: "codex", Cwd: "/p", Status: "running", Managed: true})
		r.flush()
		l.set(true, engine.Waiting{Session: "s1", Conversation: "c", Named: true, Requests: []engine.WaitingRequest{{ID: "q1", Item: question("q1", "missing"), FormAdapter: "codex"}}})
		r.term.SessionChanged(session.Session{ID: "s1", Name: "s1", Agent: "codex", Cwd: "/p", Status: "running", Managed: true})
		r.flush()
		if _, err := r.st.Recover(t.Context()); err != nil {
			t.Fatal(err)
		}
		before := read(t, r.st)
		if len(openIn(before)) != 1 {
			t.Fatal("setup missing question")
		}
		for _, q := range before.requests {
			c := before.convs[q.ConversationID]
			got, w, err := r.st.Admit(t.Context(), "phone", "ans", store.Answer{ConversationID: c.ID, Generation: c.Generation, RunID: q.RunID, RequestID: q.ID, RequestRev: q.Rev, ChoiceID: q.Choices[0].ID, Text: "ok"}, store.Admission{})
			if err != nil || w.EffectID == "" {
				t.Fatalf("admit %s %s %v", got.State, got.Reason, err)
			}
			res, err := r.st.Claim(t.Context(), store.ClaimRequest{EffectID: w.EffectID, Correlation: "ans", Mark: store.Mark{Feed: store.TerminalFeed, Identity: c.Generation}})
			if err != nil || !res.Claimed {
				t.Fatalf("claim %s %v", res.Reason, err)
			}
			l.set(true, engine.Waiting{Session: "s1", Conversation: "c", Named: true})
			if err := r.st.RecordAnswer(t.Context(), w.EffectID, store.AnswerAcknowledged, ""); err != nil {
				t.Fatal(err)
			}
		}
		st := read(t, r.st)
		if len(openIn(st)) != 0 || len(st.convs) != 1 {
			r.close()
			t.Fatal("setup")
		}
		for id, c := range st.convs {
			b, err := r.term.Bind(t.Context(), id)
			if err != nil {
				t.Fatal(err)
			}
			u := st.runs[c.ActiveRunID]
			if u == nil || u.Phase != "running" {
				r.close()
				t.Fatalf("pass %d active real turn missing", i)
			}
			if b.ActiveRun != "t2" {
				got, _, err := r.st.Admit(t.Context(), "phone", "stop2", store.Stop{ConversationID: id, Generation: c.Generation, RunID: u.ID, RunRev: u.Rev}, store.Admission{RunNative: b.ActiveRun, LiveStop: true})
				t.Errorf("pass %d, store running, binding=%q stop=%s/%s err=%v", i, b.ActiveRun, got.State, got.Reason, err)
			}
		}
		r.close()
	}
}

// Two questions on runs made up for them, the later one just answered: the
// store shows the one still open, the binding may not yet, and a stop for
// it goes out all the same.
func TestAStopBetweenTwoQuestionsReachesTheAgent(t *testing.T) {
	dir := t.TempDir()
	l := &live{ok: true}
	opt := Options{Describe: describe("codex", false), Waiting: l.waiting, Sessions: func(context.Context) ([]string, error) { return []string{"s1"}, nil }}
	l.set(true, engine.Waiting{Session: "s1", Conversation: "c", Named: true})
	q1 := engine.WaitingRequest{ID: "q1", Item: question("q1", "unknown1"), FormAdapter: "codex"}
	q2 := engine.WaitingRequest{ID: "q2", Item: question("q2", "unknown2"), FormAdapter: "codex"}
	q2.Item.At = t0.Add(time.Minute)
	pub := engine.Published{Session: "s1", Adapter: "codex", Conversation: "c", Named: true, Mapped: true, History: engine.HistoryComplete}
	for i := 0; i < 1; i++ {
		r := newRig(t, dir, opt)
		r.session("s1", "codex", "/p", 10)
		l.set(true, engine.Waiting{Session: "s1", Conversation: "c", Named: true, Requests: []engine.WaitingRequest{q1}})
		r.term.Published(pub)
		r.term.SessionChanged(session.Session{ID: "s1", Name: "s1", Agent: "codex", Cwd: "/p", Status: "running", Managed: true})
		r.flush()
		l.set(true, engine.Waiting{Session: "s1", Conversation: "c", Named: true, Requests: []engine.WaitingRequest{q1, q2}})
		r.term.SessionChanged(session.Session{ID: "s1", Name: "s1", Agent: "codex", Cwd: "/p", Status: "running", Managed: true})
		r.flush()
		if _, err := r.st.Recover(t.Context()); err != nil {
			t.Fatal(err)
		}
		before := read(t, r.st)
		if len(openIn(before)) != 2 {
			t.Fatal("setup missing question")
		}
		for _, q := range before.requests {
			c := before.convs[q.ConversationID]
			if q.RunID != c.ActiveRunID {
				continue
			}
			got, w, err := r.st.Admit(t.Context(), "phone", "ans", store.Answer{ConversationID: c.ID, Generation: c.Generation, RunID: q.RunID, RequestID: q.ID, RequestRev: q.Rev, ChoiceID: q.Choices[0].ID, Text: "ok"}, store.Admission{})
			if err != nil || w.EffectID == "" {
				t.Fatalf("admit %s %s %v", got.State, got.Reason, err)
			}
			res, err := r.st.Claim(t.Context(), store.ClaimRequest{EffectID: w.EffectID, Correlation: "ans", Mark: store.Mark{Feed: store.TerminalFeed, Identity: c.Generation}})
			if err != nil || !res.Claimed {
				t.Fatalf("claim %s %v", res.Reason, err)
			}
			l.set(true, engine.Waiting{Session: "s1", Conversation: "c", Named: true, Requests: []engine.WaitingRequest{q1}})
			if err := r.st.RecordAnswer(t.Context(), w.EffectID, store.AnswerAcknowledged, ""); err != nil {
				t.Fatal(err)
			}
		}
		st := read(t, r.st)
		if len(openIn(st)) != 1 || len(st.convs) != 1 {
			r.close()
			t.Fatal("setup")
		}
		for id, c := range st.convs {
			b, err := r.term.Bind(t.Context(), id)
			if err != nil {
				t.Fatal(err)
			}
			u := st.runs[c.ActiveRunID]
			if u == nil || u.Phase != "waiting" {
				r.close()
				t.Fatalf("pass %d active real turn missing", i)
			}
			// As the dispatcher asks: the run and the open questions by the
			// binding. The question shown is open, so the stop is let through.
			got, w, err := r.st.Admit(t.Context(), "phone", "stop2", store.Stop{ConversationID: id, Generation: c.Generation, RunID: u.ID, RunRev: u.Rev},
				store.Admission{RunNative: b.ActiveRun, OpenRequests: b.OpenRequests, LiveStop: true})
			if err != nil || got.State != "accepted" || w.EffectID == "" {
				t.Errorf("binding %q with %v open: stop %s/%s, %v", b.ActiveRun, b.OpenRequests, got.State, got.Reason, err)
			}
		}
		r.close()
	}
}
