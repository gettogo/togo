package terminal

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/engine"
	"github.com/gettogo/togo/helper/internal/workspace/store"
)

// refuseDeparture refuses, as invalid, the first departures it is given,
// and notes when each was tried and whether session s1 had another
// conversation written online before one went through.
type refuseDeparture struct {
	*store.Store
	refuse  int
	mu      sync.Mutex
	tries   []time.Time
	written bool
	early   []string
}

func (o *refuseDeparture) RecordReading(ctx context.Context, r store.Reading) error {
	u := r.Conversation
	o.mu.Lock()
	defer o.mu.Unlock()
	if u != nil && u.Departs {
		o.tries = append(o.tries, time.Now())
		if len(o.tries) <= o.refuse {
			return fmt.Errorf("refused: %w", store.ErrInvalid)
		}
	}
	err := o.Store.RecordReading(ctx, r)
	switch {
	case err != nil:
	case u != nil && u.Departs:
		o.written = true
	case u != nil && u.SessionID == "s1" && u.Availability == "online" && !o.written:
		o.early = append(o.early, r.ConversationID)
	}
	return err
}

// The store refuses a departure as invalid, again and again. The refusal
// is said once in the log; the departure is tried again alone, each time
// later, and is never counted as written before it is. The next
// conversation goes online only after it, and what the one that left
// still had to say is written in a reading of its own.
func TestARefusedDepartureIsWrittenAlone(t *testing.T) {
	l, items := liveTurn()
	retry := 5 * time.Millisecond
	r := newRig(t, t.TempDir(), Options{Waiting: l.waiting, SourceEnd: atEnd, Retry: retry})
	defer r.close()
	r.session("s1", "codex", "/w", 4)
	publishCodex(r, "s1", "n", 0, items...)
	spy := &refuseDeparture{Store: r.st, refuse: 3}
	r.term.Attach(spy)
	l.set(true, engine.Waiting{Session: "s1", Conversation: "n2", Named: true})
	publishCodex(r, "s1", "n2", 0, harness.Item{ID: "u2", Kind: harness.KindUser, At: t0, User: &harness.UserBody{Text: "next", Source: "desk"}})
	got := conversationsOf(t, r)
	left := ConversationID(host, "s1", "n")
	if got[left] != "offline" || got[ConversationID(host, "s1", "n2")] != "online" {
		t.Fatalf("after a refused departure: %v", got)
	}
	spy.mu.Lock()
	tries, early := spy.tries, spy.early
	spy.mu.Unlock()
	if len(tries) != 4 || len(early) > 0 {
		t.Fatalf("%d tries, online before the departure: %v", len(tries), early)
	}
	if gap := tries[3].Sub(tries[2]); gap < 4*retry {
		t.Fatalf("the third retry came after %v, want a growing delay", gap)
	}
	for _, q := range read(t, r.st).requests {
		if q.ConversationID == left && q.State == "open" {
			t.Fatalf("the question of the one that left is still open: %+v", q)
		}
	}
	n := 0
	for _, line := range r.logs {
		if strings.Contains(line, "refused a departure") {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("the refusal was logged %d times, want once", n)
	}
}

// twoSessions records, after every reading, a session of s1 and s2 with
// more than one conversation online.
type twoSessions struct {
	*store.Store
	mu    sync.Mutex
	twice []string
}

func (o *twoSessions) RecordReading(ctx context.Context, r store.Reading) error {
	if err := o.Store.RecordReading(ctx, r); err != nil {
		return err
	}
	for _, s := range []string{"s1", "s2"} {
		if on, err := o.OnlineOf(ctx, s); err == nil && len(on) > 1 {
			o.mu.Lock()
			o.twice = append(o.twice, s)
			o.mu.Unlock()
		}
	}
	return nil
}

// A chat leaves session s1 for another one there and is taken up in
// session s2 before its departure is written. Its departure from s1 is
// still owed: neither session has two conversations online at once.
func TestAChatTakenUpElsewhereBeforeItsDepartureIsWritten(t *testing.T) {
	for i := range 20 {
		r := newRig(t, t.TempDir(), Options{SourceEnd: atEnd})
		r.session("s1", "codex", "/w", 4)
		r.session("s2", "codex", "/w", 5)
		publishCodex(r, "s1", "x", 0)
		publishCodex(r, "s2", "y", 0)
		r.term.Attach(nil)
		for _, p := range []struct{ s, n string }{{"s1", "z"}, {"s2", "x"}} {
			r.term.Published(engine.Published{Session: p.s, Adapter: "codex", Conversation: p.n, Named: true, Mapped: true,
				Status: &harness.StatusBlock{Model: "m"}})
		}
		spy := &twoSessions{Store: r.st}
		r.term.Attach(spy)
		r.flush()
		spy.mu.Lock()
		twice := spy.twice
		spy.mu.Unlock()
		r.close()
		if len(twice) > 0 {
			t.Fatalf("round %d: two conversations online in %v", i, twice)
		}
	}
}
