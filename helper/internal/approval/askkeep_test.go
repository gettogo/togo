package approval

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/wire"
)

// fixedClock stands still: stamps are whole seconds, so a lifetime of
// milliseconds is only measured by the store's timers.
func fixedClock() time.Time { return time.Date(2026, 11, 21, 12, 0, 0, 0, time.UTC) }

// An ask the engine offered for an agent's question lasts while the
// question is open: each lifetime it is renewed and announced again, and
// it can still be answered after several lifetimes. Once the question is
// not open it closes as expired, as before.
func TestOfferedAskLastsWhileItsQuestionIsOpen(t *testing.T) {
	pub := &fakePub{}
	st := New(Config{Tmux: &fakeTmux{}, Pub: pub, Clock: fixedClock, TTL: 50 * time.Millisecond})
	id := "s_aaaaaaaaaa"
	a, ch := st.OpenAsk(context.Background(), wire.AskParams{SessionID: &id, Title: "Ship it?", Options: []string{"Yes", "No"}})
	var open atomic.Bool
	open.Store(true)
	st.KeepOpen(a.RequestID, open.Load)
	eventually(t, "three renewals", func() bool { return opensOf(pub, a.RequestID) >= 4 })
	if got := pub.closed(); len(got) != 0 {
		t.Fatalf("closed while its question is open: %v", got)
	}
	if pend := st.Pending(""); len(pend) != 1 {
		t.Fatalf("the ask is not listed: %+v", pend)
	}
	open.Store(false)
	eventually(t, "the ask to close once its question is not open", func() bool { return len(pub.closed()) == 1 })
	if got := pub.closed(); got[0] != wire.ResolutionExpired {
		t.Fatalf("closed as %v, want expired", got)
	}
	if d, ok := <-ch; ok {
		t.Fatalf("a closed ask received %q", d)
	}
}

func TestOfferedAskAnsweredAfterSeveralLifetimes(t *testing.T) {
	pub := &fakePub{}
	st := New(Config{Tmux: &fakeTmux{}, Pub: pub, Clock: fixedClock, TTL: 50 * time.Millisecond})
	id := "s_aaaaaaaaaa"
	a, ch := st.OpenAsk(context.Background(), wire.AskParams{SessionID: &id, Title: "Ship it?", Options: []string{"Yes", "No"}})
	st.KeepOpen(a.RequestID, func() bool { return true })
	eventually(t, "two renewals", func() bool { return opensOf(pub, a.RequestID) >= 3 })
	if err := st.Answer(context.Background(), a.RequestID, "option:1", wire.ByPhone); err != nil {
		t.Fatalf("answer: %v", err)
	}
	if d := <-ch; d != "Yes" {
		t.Fatalf("the ask received %q, want Yes", d)
	}
}

// A `togo ask` has no engine behind it: its lifetime ends it, and a
// callback registered for it is ignored.
func TestAskWithoutAnOfferIsNotKept(t *testing.T) {
	pub := &fakePub{}
	st := New(Config{Tmux: &fakeTmux{}, Pub: pub, Clock: fixedClock, TTL: 50 * time.Millisecond})
	a, _ := st.OpenAsk(context.Background(), wire.AskParams{Title: "Ship it?", Options: []string{"Yes"}})
	eventually(t, "the ask to expire", func() bool { return len(pub.closed()) == 1 })
	if got := pub.closed(); got[0] != wire.ResolutionExpired || opensOf(pub, a.RequestID) != 1 {
		t.Fatalf("closed %v, opened %d times", got, opensOf(pub, a.RequestID))
	}
}

// A question answered at the desk or the phone closes its ask; the ask is
// not renewed after that.
func TestKeptAskClosedByAnAnswerIsNotRenewed(t *testing.T) {
	pub := &fakePub{}
	st := New(Config{Tmux: &fakeTmux{}, Pub: pub, Clock: fixedClock, TTL: 50 * time.Millisecond})
	a, _ := st.OpenAsk(context.Background(), wire.AskParams{Title: "Ship it?", Options: []string{"Yes"}})
	var asked atomic.Int32
	st.KeepOpen(a.RequestID, func() bool { asked.Add(1); return true })
	st.CloseDesk(a.RequestID)
	time.Sleep(0)
	eventually(t, "the entry to be forgotten", func() bool {
		st.mu.Lock()
		defer st.mu.Unlock()
		_, ok := st.entries[a.RequestID]
		return !ok
	})
	if got := pub.closed(); len(got) != 1 || got[0] != wire.ResolutionDesk || asked.Load() != 0 {
		t.Fatalf("closed %v, asked %d times", got, asked.Load())
	}
}
