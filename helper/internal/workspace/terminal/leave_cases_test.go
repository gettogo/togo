package terminal

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/engine"
	"github.com/gettogo/togo/helper/internal/workspace/store"
)

type unreadRequests struct {
	*twoSessions
	n atomic.Int32
}

func (s *unreadRequests) OpenRequests(ctx context.Context, id string) ([]store.OpenRequest, error) {
	if s.n.Add(1) <= 5 {
		return nil, errors.New("temporarily unavailable")
	}
	return s.Store.OpenRequests(ctx, id)
}
func restartedWithRequestsUnread(t *testing.T) {
	dir := t.TempDir()
	r := newRig(t, dir, Options{SourceEnd: atEnd})
	r.session("s1", "codex", "/w", 4)
	publishCodex(r, "s1", "A", 0)
	r.close()
	r = newRig(t, dir, Options{SourceEnd: atEnd, Retry: time.Millisecond * 20})
	defer r.close()
	r.session("s1", "codex", "/w", 9)
	spy := &unreadRequests{twoSessions: &twoSessions{Store: r.st}}
	r.term.Attach(spy)
	publishCodex(r, "s1", "B", 0)
	spy.mu.Lock()
	defer spy.mu.Unlock()
	if len(spy.twice) > 0 {
		t.Errorf("two online in %v after %d reads", spy.twice, spy.n.Load())
	}
}
func redirectAfterACrash(t *testing.T) {
	dir := t.TempDir()
	r := newRig(t, dir, Options{SourceEnd: atEnd, Retry: time.Millisecond * 10})
	r.session("s1", "codex", "/w", 4)
	r.session("s2", "codex", "/w", 6)
	publishCodex(r, "s1", "A", 0)
	publishCodex(r, "s1", "X", 1)
	publishCodex(r, "s2", "", 0)
	publishCodex(r, "s2", "A", 0)
	id := ConversationID(host, "s2", "")
	if got, err := r.st.Current(context.Background(), id); err != nil || got == id {
		r.close()
		t.Fatalf("not merged %s %v", got, err)
	}
	spy := &crashAfter{twoSessions: twoSessions{Store: r.st}}
	r.term.Attach(spy)
	post(r, "s2", "B")
	for i := 0; i < 500 && !spy.dead.Load(); i++ {
		time.Sleep(time.Millisecond * 2)
	}
	r.close()
	if !spy.dead.Load() {
		t.Fatal("didn't crash")
	}
	r = newRig(t, dir, Options{SourceEnd: atEnd})
	defer r.close()
	r.session("s2", "codex", "/w", 6)
	publishCodex(r, "s2", "", 0)
	t.Logf("after blank: %v", shownBy(t, r.st, "s2"))
	publishCodex(r, "s2", "B", 0)
	if got := shownBy(t, r.st, "s2"); len(got) != 1 || got[0] != "B" {
		t.Errorf("after B: %v", got)
	}
}

type holdOneOffline struct {
	*twoSessions
	held bool
}

func (s *holdOneOffline) RecordReading(ctx context.Context, r store.Reading) error {
	if u := r.Conversation; u != nil && u.Availability == "offline" && !s.held {
		s.held = true
		return errors.New("busy")
	}
	return s.twoSessions.RecordReading(ctx, r)
}
func TestMergesAndSplitsKeepOneOnline(t *testing.T) {
	t.Run("redirect", redirectAfterACrash)
	t.Run("split", func(t *testing.T) {
		r := newRig(t, t.TempDir(), Options{SourceEnd: atEnd, Retry: time.Millisecond * 50})
		defer r.close()
		r.session("s1", "codex", "/w", 4)
		r.session("s2", "codex", "/w", 6)
		publishCodex(r, "s1", "A", 0)
		publishCodex(r, "s1", "B", 1)
		publishCodex(r, "s2", "A", 0)
		publishCodex(r, "s2", "C", 1)
		publishCodex(r, "s1", "A", 2)
		on, err := r.st.OnlineOf(context.Background(), "s1")
		if err != nil || len(on) != 1 {
			t.Fatalf("bad return: %v %v", on, err)
		}
		t.Logf("A is online under %v and the worker shows %v", on[0].ID, r.shown("s1"))
		if on[0].ID != r.shown("s1") {
			t.Error("wrong binding")
		}
		spy := &holdOneOffline{twoSessions: &twoSessions{Store: r.st}}
		r.term.Attach(spy)
		publishCodex(r, "s1", "D", 3)
		spy.mu.Lock()
		defer spy.mu.Unlock()
		if len(spy.twice) > 0 {
			t.Errorf("two online in %v", spy.twice)
		}
	})
}

type questionsOpen struct {
	*store.Store
	held  bool
	twice atomic.Bool
}

func (s *questionsOpen) RecordReading(ctx context.Context, r store.Reading) error {
	if u := r.Conversation; u != nil && u.Availability == "offline" && !s.held {
		s.held = true
		return errors.New("busy")
	}
	err := s.Store.RecordReading(ctx, r)
	qs, _ := s.OpenRequests(ctx, "s1")
	n := 0
	for _, q := range qs {
		if q.Native == "q2" {
			n++
		}
	}
	if n > 1 {
		s.twice.Store(true)
	}
	return err
}
func TestLeavingSettlesWhatTheRecordHeld(t *testing.T) {
	t.Run("read", restartedWithRequestsUnread)
	t.Run("question", func(t *testing.T) {
		dir := t.TempDir()
		l, items := liveTurn()
		opt := Options{Waiting: l.waiting, SourceEnd: atEnd, Describe: describe("codex", false), Retry: time.Millisecond * 30}
		r := newRig(t, dir, opt)
		r.session("s1", "codex", "/w", 4)
		publishCodex(r, "s1", "n", 0, items...)
		r.close()
		q := question("q2", "turn-2")
		q.At = t0.Add(time.Minute)
		w := engine.Waiting{Session: "s1", Requests: []engine.WaitingRequest{{ID: "q2", Item: q}}}
		l.set(true, w)
		r = newRig(t, dir, opt)
		defer r.close()
		spy := &questionsOpen{Store: r.st}
		r.term.Attach(spy)
		r.session("s1", "codex", "/w", 9)
		ahead(r)
		liveIn(t, r)
		w.Conversation, w.Named = "n2", true
		l.set(true, w)
		publishCodex(r, "s1", "n2", 0, harness.Item{ID: "turn-2", TurnID: "turn-2", Kind: harness.KindTurn, At: q.At, Turn: &harness.TurnBody{State: harness.StateRunning, Started: q.At}}, q)
		if spy.twice.Load() {
			t.Error("q2 simultaneously open twice")
		}
	})
	t.Run("history", func(t *testing.T) {
		dir := t.TempDir()
		r := newRig(t, dir, Options{SourceEnd: atEnd})
		r.session("s1", "codex", "/w", 4)
		publishCodex(r, "s1", "A", 0)
		// Only B's arrival is written, then the helper is killed: nothing
		// of A's own leaving reaches the record.
		spy := &arrivalOnly{Store: r.st, native: "B"}
		r.term.Attach(spy)
		post(r, "s1", "B")
		for i := 0; i < 500 && !spy.dead.Load(); i++ {
			time.Sleep(time.Millisecond * 2)
		}
		r.close()
		if !spy.dead.Load() {
			t.Fatal("didn't crash")
		}
		r = newRig(t, dir, Options{SourceEnd: atEnd})
		defer r.close()
		r.session("s1", "codex", "/w", 4)
		publishCodex(r, "s1", "B", 0)
		a := read(t, r.st).convs[ConversationID(host, "s1", "A")]
		if a.History == "loading" {
			t.Errorf("after restart A is %s and %s", a.Availability, a.History)
		}
	})
}

type holdOneEnd struct {
	*twoSessions
	held bool
}

func (s *holdOneEnd) RecordReading(ctx context.Context, r store.Reading) error {
	if u := r.Conversation; u != nil && u.Availability == "ended" && !s.held {
		s.held = true
		return errors.New("busy")
	}
	return s.twoSessions.RecordReading(ctx, r)
}
func TestAnEndedChatAndTheNextOne(t *testing.T) {
	for _, move := range []string{"stay", "move", "end"} {
		t.Run(move, func(t *testing.T) {
			r := newRig(t, t.TempDir(), Options{SourceEnd: atEnd, Retry: time.Millisecond * 20})
			defer r.close()
			r.session("s1", "codex", "/w", 4)
			r.session("s2", "codex", "/w", 6)
			publishCodex(r, "s1", "A", 0)
			r.term.Attach(nil)
			if move == "stay" {
				post(r, "s1", "B")
				post(r, "s2", "A")
				post(r, "s2", "C")
				post(r, "s1", "A")
			} else {
				r.mu.Lock()
				info := r.info["s1"]
				r.mu.Unlock()
				info.Status = "ended"
				r.term.SessionChanged(info)
				if move == "move" {
					post(r, "s2", "A")
				}
				r.session("s1", "codex", "/w", 9)
				r.term.AgentRelaunched("s1")
				post(r, "s1", "B")
				info.Status = "running"
				r.term.SessionChanged(info)
			}
			spy := &holdOneEnd{twoSessions: &twoSessions{Store: r.st}}
			r.term.Attach(spy)
			r.flush()
			one, two := shownBy(t, r.st, "s1"), shownBy(t, r.st, "s2")
			spy.mu.Lock()
			defer spy.mu.Unlock()
			t.Logf("s1 %v, s2 %v", one, two)
			if len(spy.twice) > 0 || len(one) != 1 || len(two) > 1 {
				t.Errorf("twice in %v", spy.twice)
			}
		})
	}
}

// holdArrival fails the arrival of one conversation until another one was
// written as offline.
type holdArrival struct {
	*twoSessions
	arrive, leave string
	left          atomic.Bool
}

func (o *holdArrival) RecordReading(ctx context.Context, r store.Reading) error {
	u := r.Conversation
	if u != nil && r.ConversationID == o.arrive && u.Availability == "online" && !o.left.Load() {
		return errors.New("not yet")
	}
	err := o.twoSessions.RecordReading(ctx, r)
	if err == nil && u != nil && r.ConversationID == o.leave && u.Availability == "offline" {
		o.left.Store(true)
	}
	return err
}

// Session s2 resumes chat A while s1 still shows it: the two are kept
// apart. Once s1 moves on, A and s2's copy are merged into the older one,
// whether the record has A offline before s1's next chat lands or not,
// and s2 is bound to the one the record has online.
func TestATwinIsMergedOnceTheOtherLeft(t *testing.T) {
	for _, first := range []string{"arrival", "leaving"} {
		t.Run(first, func(t *testing.T) {
			r := newRig(t, t.TempDir(), Options{SourceEnd: atEnd, Retry: 5 * time.Millisecond})
			defer r.close()
			r.session("s1", "codex", "/w", 4)
			r.session("s2", "codex", "/w", 6)
			publishCodex(r, "s1", "A", 0)
			publishCodex(r, "s2", "A", 0)
			a := ConversationID(host, "s1", "A")
			if r.shown("s2") == a {
				t.Fatal("setup: s2 took A while s1 showed it")
			}
			spy := &twoSessions{Store: r.st}
			if first == "leaving" {
				r.term.Attach(&holdArrival{twoSessions: spy, arrive: ConversationID(host, "s1", "B"), leave: a})
			} else {
				r.term.Attach(spy)
			}
			publishCodex(r, "s1", "B", 0)
			on, err := r.st.OnlineOf(context.Background(), "s2")
			spy.mu.Lock()
			twice := spy.twice
			spy.mu.Unlock()
			if err != nil || len(twice) > 0 || len(on) != 1 || on[0].ID != a || r.shown("s2") != a {
				t.Fatalf("s2 has %v online and shows %s; twice in %v", on, r.shown("s2"), twice)
			}
		})
	}
}

// arrivalOnly fails every reading but the one that brings the chat named
// native online, and every one after it: a helper killed right after the
// next conversation arrived.
type arrivalOnly struct {
	*store.Store
	native string
	dead   atomic.Bool
}

func (o *arrivalOnly) RecordReading(ctx context.Context, r store.Reading) error {
	u := r.Conversation
	if o.dead.Load() || u == nil || u.Availability != "online" || u.Native != o.native {
		return errors.New("not yet")
	}
	err := o.Store.RecordReading(ctx, r)
	if err == nil {
		o.dead.Store(true)
	}
	return err
}
