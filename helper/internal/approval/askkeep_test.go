package approval

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/detect"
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

// stepClock is a clock a test moves by hand.
type stepClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *stepClock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }

func (c *stepClock) add(d time.Duration) { c.mu.Lock(); defer c.mu.Unlock(); c.t = c.t.Add(d) }

// keptAskAtExpiry opens an offered ask whose question reports open, then
// moves the clock to its expiry. The TTL is long, so its timer has not run:
// the store lists the ask, and only the answer can see it is due.
func keptAskAtExpiry(t *testing.T, open func() bool) (*Store, *fakePub, wire.Approval, <-chan string) {
	t.Helper()
	clock := &stepClock{t: fixedClock()}
	pub := &fakePub{}
	st := New(Config{Tmux: &fakeTmux{}, Pub: pub, Clock: clock.now, TTL: time.Hour})
	id := "s_aaaaaaaaaa"
	a, ch := st.OpenAsk(context.Background(), wire.AskParams{SessionID: &id, Title: "Ship it?", Options: []string{"Yes", "No"}})
	st.KeepOpen(a.RequestID, open)
	clock.add(time.Hour)
	if pend := st.Pending(""); len(pend) != 1 || pend[0].RequestID != a.RequestID {
		t.Fatalf("the ask is not listed at its expiry: %+v", pend)
	}
	return st, pub, a, ch
}

// An answer that comes after the expiry but before the timer renewed the
// ask is taken while the question is open, and only once.
func TestOfferedAskAnsweredPastItsExpiryBeforeItsRenewal(t *testing.T) {
	st, pub, a, ch := keptAskAtExpiry(t, func() bool { return true })
	if err := st.Answer(context.Background(), a.RequestID, "option:1", wire.ByPhone); err != nil {
		t.Fatalf("the listed ask refused the answer at its expiry: %v", err)
	}
	if d := <-ch; d != "Yes" {
		t.Fatalf("the ask received %q, want Yes", d)
	}
	err := st.Answer(context.Background(), a.RequestID, "option:2", wire.ByPhone)
	wantConflict(t, err, wire.ConflictAnswered, wire.ByPhone)
	if got := pub.closed(); len(got) != 1 || got[0] != wire.ResolutionPhone {
		t.Fatalf("closed %v, want [phone]", got)
	}
}

// Past its expiry, an ask whose question is no longer open, or that was
// already closed, still refuses the answer.
func TestOfferedAskPastItsExpiryRefusesWhenGone(t *testing.T) {
	st, pub, a, ch := keptAskAtExpiry(t, func() bool { return false })
	err := st.Answer(context.Background(), a.RequestID, "option:1", wire.ByPhone)
	wantConflict(t, err, wire.ConflictExpired, "")
	if d, ok := <-ch; ok {
		t.Fatalf("a closed ask received %q", d)
	}
	if got := pub.closed(); len(got) != 1 || got[0] != wire.ResolutionExpired {
		t.Fatalf("closed %v, want [expired]", got)
	}

	var asked atomic.Int32
	st, _, a, _ = keptAskAtExpiry(t, func() bool { asked.Add(1); return true })
	st.CloseDesk(a.RequestID)
	err = st.Answer(context.Background(), a.RequestID, "option:1", wire.ByPhone)
	wantConflict(t, err, wire.ConflictAnswered, wire.ByDesk)
	if asked.Load() != 0 {
		t.Fatal("a closed ask was checked for renewal")
	}
}

// A screen approval answered after its expiry but before its timer ran is
// renewed and answered while its prompt is shown. One whose prompt left is
// refused (TestAnswerPastExpiresAtIsExpired).
func TestScreenApprovalAnsweredPastItsExpiryBeforeItsRenewal(t *testing.T) {
	clock := &stepClock{t: fixedClock()}
	tm := &fakeTmux{screen: menu}
	pub := &fakePub{}
	st := New(Config{Tmux: tm, Pub: pub, Clock: clock.now, TTL: time.Hour})
	p, ok := detect.Detect(menu)
	if !ok {
		t.Fatal("the menu is not detected")
	}
	const id = "s_aaaaaaaaaa"
	st.PromptSeen(context.Background(), id, p)
	a := st.Pending(id)[0]
	clock.add(time.Hour)
	if err := st.Answer(context.Background(), a.RequestID, "approve", wire.ByPhone); err != nil {
		t.Fatalf("the shown prompt refused the answer at its expiry: %v", err)
	}
	if got := pub.closed(); len(got) != 1 || got[0] != wire.ResolutionPhone {
		t.Fatalf("closed %v, want [phone]", got)
	}
}

// The timer of a lifetime an answer already renewed does nothing: no
// second renewal, no check of the question, no close.
func TestRenewedLifetimeIgnoresTheEarlierTimer(t *testing.T) {
	pub := &fakePub{}
	st := New(Config{Tmux: &fakeTmux{}, Pub: pub, Clock: fixedClock, TTL: time.Hour})
	a, _ := st.OpenAsk(context.Background(), wire.AskParams{Title: "Ship it?", Options: []string{"Yes"}})
	var asked atomic.Int32
	st.KeepOpen(a.RequestID, func() bool { asked.Add(1); return true })
	if !st.extend(a.RequestID) {
		t.Fatal("the ask was not renewed")
	}
	st.expire(a.RequestID, 0)
	if asked.Load() != 1 || opensOf(pub, a.RequestID) != 2 || len(pub.closed()) != 0 || len(st.Pending("")) != 1 {
		t.Fatalf("the earlier timer acted: checked %d, opened %d, closed %v", asked.Load(), opensOf(pub, a.RequestID), pub.closed())
	}
}

// An answer that arrives just before the expiry and waits on the pane lock
// while the expiry passes (a prompt being read, another answer typing) is
// taken while its prompt is still shown.
func TestAnswerWaitingOnThePaneLockAcrossItsExpiry(t *testing.T) {
	clock := &stepClock{t: fixedClock()}
	pub := &fakePub{}
	st := New(Config{Tmux: &fakeTmux{screen: menu}, Pub: pub, Clock: clock.now, TTL: time.Hour})
	p, _ := detect.Detect(menu)
	const id = "s_aaaaaaaaaa"
	st.PromptSeen(context.Background(), id, p)
	a := st.Pending(id)[0]
	clock.add(time.Hour - time.Millisecond)
	mu := st.lockFor(id)
	mu.Lock()
	done := make(chan error, 1)
	go func() { done <- st.Answer(context.Background(), a.RequestID, "approve", wire.ByPhone) }()
	time.Sleep(100 * time.Millisecond)
	clock.add(2 * time.Millisecond)
	mu.Unlock()
	if err := <-done; err != nil {
		t.Fatalf("the shown prompt refused the answer that waited across its expiry: %v", err)
	}
	if got := pub.closed(); len(got) != 1 || got[0] != wire.ResolutionPhone {
		t.Fatalf("closed %v, want [phone]", got)
	}
}

// The renewal timer runs to the stored expiry, a whole second, not a full
// TTL from the exact time: at 0.9 s past a second with a 1 s TTL, the
// expiry is 0.1 s away, and every renewal on this standing clock is too.
func TestRenewalTimerRunsToTheStoredExpiry(t *testing.T) {
	at := fixedClock().Add(900 * time.Millisecond)
	pub := &fakePub{}
	st := New(Config{Tmux: &fakeTmux{}, Pub: pub, Clock: func() time.Time { return at }, TTL: time.Second})
	a, _ := st.OpenAsk(context.Background(), wire.AskParams{Title: "Ship it?", Options: []string{"Yes"}})
	if want := fixedClock().Add(time.Second); !a.ExpiresAt.Equal(want) {
		t.Fatalf("expires at %v, want %v", a.ExpiresAt, want)
	}
	st.KeepOpen(a.RequestID, func() bool { return true })
	time.Sleep(700 * time.Millisecond)
	if n := opensOf(pub, a.RequestID); n < 3 {
		t.Fatalf("opened %d times in 0.7 s, want the timer at each stored expiry (0.1 s)", n)
	}
}

// Two renewals of one lifetime at once, the timer's and an answer's, renew
// it once: one new expiry, one announcement.
func TestTwoRenewalsOfOneLifetimeRenewOnce(t *testing.T) {
	pub := &fakePub{}
	st := New(Config{Tmux: &fakeTmux{}, Pub: pub, Clock: fixedClock, TTL: time.Hour})
	a, _ := st.OpenAsk(context.Background(), wire.AskParams{Title: "Ship it?", Options: []string{"Yes"}})
	var waiting atomic.Int32
	release := make(chan struct{})
	st.KeepOpen(a.RequestID, func() bool { waiting.Add(1); <-release; return true })
	var wg sync.WaitGroup
	for range 2 {
		wg.Add(1)
		go func() { defer wg.Done(); st.extend(a.RequestID) }()
	}
	eventually(t, "both renewals checking the question", func() bool { return waiting.Load() == 2 })
	close(release)
	wg.Wait()
	if n := opensOf(pub, a.RequestID); n != 2 {
		t.Fatalf("announced %d times, want the open and one renewal", n)
	}
}
