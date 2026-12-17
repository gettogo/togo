package dispatch

import (
	"context"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/wire/workspace"
	"github.com/gettogo/togo/helper/internal/workspace/store"
)

// flakyRoster passes the first pass binds and then, for fail more, gives
// the binding of a look that could not finish this time: incomplete and
// passing, as terminal.Bind does when the end of the record or the
// process could not be read. It counts every bind.
type flakyRoster struct {
	*testRoster
	mu         sync.Mutex
	pass, fail int
	binds      atomic.Int64
}

func (f *flakyRoster) Bind(ctx context.Context, id string) (Binding, error) {
	f.binds.Add(1)
	b, err := f.testRoster.Bind(ctx, id)
	f.mu.Lock()
	defer f.mu.Unlock()
	switch {
	case f.pass > 0:
		f.pass--
	case f.fail > 0:
		f.fail--
		b.Complete, b.Passing, b.Reason = false, true, "the end of the agent's record could not be read this time"
	}
	return b, err
}

func (f *flakyRoster) arm(pass, fail int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pass, f.fail = pass, fail
}

// waitRig is a served Pi chat whose binding the test controls.
func waitRig(t *testing.T) (*rig, *flakyRoster, *Service, *Lane) {
	t.Helper()
	r := newRig(t, false, nil)
	r.lane.Handback()
	f := &flakyRoster{testRoster: &testRoster{}}
	f.set(r.bind.b)
	s := Start(t.Context(), r.db, r.Engine, f, f)
	t.Cleanup(s.Close)
	return r, f, s, waitForLane(t, s, "chat")
}

func sendNow(t *testing.T, s *Service, id, text string) workspace.Receipt {
	t.Helper()
	send := store.Send{ConversationID: "chat", Generation: "g", Mode: "now", Content: &store.Content{Text: text}}
	got, err := s.Command(t.Context(), "owner", id, send)
	if err != nil || got.State != "accepted" {
		t.Fatal(got, err)
	}
	return got
}

// An accepted "now" send meets a moment in which it cannot go yet: the
// lane is sampling the pane, or a look at the agent could not finish.
// Neither says the agent is not there. The send waits, goes once, and
// is not withdrawn as not sent.
func TestAcceptedNowSendWaitsOutAMomentaryNo(t *testing.T) {
	for _, moment := range []string{"pane sampled", "look unfinished"} {
		t.Run(moment, func(t *testing.T) {
			r, f, s, l := waitRig(t)
			if moment == "pane sampled" {
				// The lane's own editor sample holds the writer, as run
				// does while it reads the pane.
				l.writing.Lock()
				time.AfterFunc(400*time.Millisecond, l.writing.Unlock)
			} else {
				// Admission sees the agent; the next looks do not finish.
				f.arm(1, 3)
			}
			sendNow(t, s, "early", "early")
			r.waitStatus(t, "early", "applied")
			if !slices.Equal(r.Term.Submitted(), []string{"early"}) {
				t.Fatal("typed", r.Term.Submitted())
			}
		})
	}
}

// A complete look that shows the agent at work is a settled no: the send
// is refused at once, not held for later.
func TestNowSendToAnAgentAtWorkIsRefusedAtOnce(t *testing.T) {
	r, f, s, l := waitRig(t)
	// Admission sees an idle agent; a turn begins before the writer looks.
	l.writing.Lock()
	sendNow(t, s, "late", "late")
	busy := r.bind.b
	busy.ActiveRun = "turn"
	f.set(busy)
	began := time.Now()
	l.writing.Unlock()
	r.waitStatus(t, "late", "withdrawn")
	if took := time.Since(began); took > 1500*time.Millisecond {
		t.Errorf("refused after %v, want within a few hundred ms", took)
	}
	f.set(r.bind.b)
	time.Sleep(nowPatience / 5)
	if got := r.Term.Submitted(); len(got) != 0 {
		t.Fatal("typed into a turn", got)
	}
}

// A question that opens while a send waits ends the wait; the send does
// not go once it is answered. The same holds when the question came and
// went between two looks: a request began and ended since the send was
// admitted.
func TestQuestionDuringTheWaitEndsIt(t *testing.T) {
	for _, seen := range []string{"while open", "after its answer"} {
		t.Run(seen, func(t *testing.T) {
			r, f, s, l := waitRig(t)
			l.writing.Lock()
			sendNow(t, s, "behind", "behind")
			asked := r.bind.b
			if seen == "while open" {
				asked.OpenRequests = []string{"question"}
				f.set(asked)
				// One look sees the question before it is answered.
				n := f.binds.Load()
				for end := time.Now().Add(5 * time.Second); f.binds.Load() == n && time.Now().Before(end); {
					time.Sleep(5 * time.Millisecond)
				}
			}
			answered := r.bind.b
			// The question opened and closed: two events, and the record grew.
			answered.Events += 2
			answered.Read += 3
			f.set(answered)
			l.writing.Unlock()
			r.waitStatus(t, "behind", "withdrawn")
			time.Sleep(nowPatience / 5)
			if got := r.Term.Submitted(); len(got) != 0 {
				t.Fatal("typed after the question", got)
			}
		})
	}
}

// The person takes the send back while it waits: it is never typed.
func TestNowSendTakenBackDuringTheWaitIsNotTyped(t *testing.T) {
	r, _, s, l := waitRig(t)
	l.writing.Lock()
	got := sendNow(t, s, "mine", "mine")
	res, handled, err := l.Stop(t.Context(), got.MessageID)
	if err != nil || !handled || res.Result != harness.ResultApplied {
		t.Fatal(res, handled, err)
	}
	l.writing.Unlock()
	r.waitStatus(t, "mine", "withdrawn")
	time.Sleep(nowPatience / 5)
	if typed := r.Term.Submitted(); len(typed) != 0 {
		t.Fatal("typed after it was taken back", typed)
	}
}

// The agent's record grows during the wait by entries that are no turn,
// as a freshly started agent writes its header, model or title: nothing
// happened the person did not see, and the send goes once.
func TestRecordThatGrowsWithoutATurnDoesNotEndTheWait(t *testing.T) {
	r, f, s, l := waitRig(t)
	l.writing.Lock()
	sendNow(t, s, "first", "first")
	grown := r.bind.b
	grown.Read += 4
	f.set(grown)
	time.AfterFunc(300*time.Millisecond, l.writing.Unlock)
	r.waitStatus(t, "first", "applied")
	if got := r.Term.Submitted(); !slices.Equal(got, []string{"first"}) {
		t.Fatal("typed", got)
	}
}

// The store takes a waiting send back itself when a real question comes
// in. The lane ends it as if it had withdrawn it: the item is gone, and
// once the question is answered a fresh send goes.
func TestSendTheStoreTookBackFreesTheLane(t *testing.T) {
	r, f, s, l := waitRig(t)
	ctx := t.Context()
	l.writing.Lock()
	sendNow(t, s, "held", "held")
	asked := r.bind.b
	asked.ActiveRun, asked.OpenRequests = "u1", []string{"q1"}
	f.set(asked)
	if err := r.db.RecordReading(ctx, store.Reading{ConversationID: "chat",
		Runs: []store.RunUpdate{{Native: "u1", Phase: "waiting", StartedAt: time.Now()}},
		Requests: []store.RequestUpdate{{RunNative: "u1", Native: "q1", Question: "Go on?", State: "open",
			Action: workspace.Action{Kind: "command", Target: "shop", Command: "go test"}, Choices: []workspace.Choice{{ID: "yes", Label: "Yes"}}}},
	}); err != nil {
		t.Fatal(err)
	}
	r.waitStatus(t, "held", "withdrawn")
	l.writing.Unlock()
	if err := r.db.RecordReading(ctx, store.Reading{ConversationID: "chat",
		Runs:     []store.RunUpdate{{Native: "u1", Phase: "completed", StartedAt: time.Now(), EndedAt: time.Now()}},
		Requests: []store.RequestUpdate{{RunNative: "u1", Native: "q1", State: "answered", ChoiceID: "yes"}},
	}); err != nil {
		t.Fatal(err)
	}
	idle := r.bind.b
	idle.Events += 2
	f.set(idle)
	// The lane lets go of the send the store took back.
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		l.mu.Lock()
		n := len(l.items)
		l.mu.Unlock()
		if n == 0 {
			break
		}
	}
	sendNow(t, s, "fresh", "fresh")
	r.waitStatus(t, "fresh", "applied")
	if got := r.Term.Submitted(); !slices.Equal(got, []string{"fresh"}) {
		t.Fatal("typed", got)
	}
}

// A turn and a question come and go after the writer's first look, at
// the selection or right after the claim: the check before every key
// sees it, and nothing is typed.
func TestTurnBetweenLookAndEnterStopsTheSend(t *testing.T) {
	for _, at := range []string{"selecting", "claimed"} {
		t.Run(at, func(t *testing.T) {
			c := &cut{}
			r := newRig(t, false, c.wrap)
			var once sync.Once
			bump := func() { once.Do(func() { r.bind.b.Events += 2 }) }
			if at == "selecting" {
				c.selecting = bump
			} else {
				c.claimed = bump
			}
			receipt, _, _ := r.lane.Submit(t.Context(), "person", "x", "now", "late")
			if receipt.MessageID == "" {
				t.Fatal("not accepted")
			}
			r.waitStatus(t, "x", "withdrawn")
			if len(r.Term.Submitted()) != 0 || len(r.Term.Pasted()) != 0 {
				t.Fatal("typed", r.Term.Log())
			}
		})
	}
}
