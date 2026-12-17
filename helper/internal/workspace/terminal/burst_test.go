package terminal

import (
	"context"
	"errors"
	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/engine"
	"github.com/gettogo/togo/helper/internal/workspace/store"
	"sync/atomic"
	"testing"
	"time"
)

// The chat moves A, B, C, B in one go, then A, C, A, and so on: after every
// reading the session has one conversation online.
func TestABurstOfMovesKeepsOneOnline(t *testing.T) {
	r := newRig(t, t.TempDir(), Options{SourceEnd: atEnd})
	defer r.close()
	r.session("s1", "codex", "/w", 4)
	spy := &oneOnline{Store: r.st}
	publishCodex(r, "s1", "A", 0)
	for i := 0; i < 32; i++ {
		r.term.Attach(nil)
		b := "B"
		if i%2 == 1 {
			b = "A"
		}
		for _, n := range []string{b, "C", b} {
			r.term.Published(engine.Published{Session: "s1", Adapter: "codex", Conversation: n, Named: true, Generation: 0, Mapped: true, Status: &harness.StatusBlock{Model: "m"}})
		}
		r.term.Attach(spy)
		r.flush()
		if got := spy.seen(); len(got) != 0 {
			t.Fatalf("burst %d to %s: two online %v", i, b, got)
		}
	}
}

// refuseLeave refuses session s1's departures while blocked and counts the
// readings of session s2.
type refuseLeave struct {
	*store.Store
	retries atomic.Int32
	other   atomic.Int32
	blocked atomic.Bool
}

func (o *refuseLeave) RecordReading(ctx context.Context, r store.Reading) error {
	if r.Conversation != nil {
		if r.Conversation.SessionID == "s1" && r.Conversation.Availability == "offline" && o.blocked.Load() {
			o.retries.Add(1)
			return errors.New("refusing departure")
		}
		if r.Conversation.SessionID == "s2" {
			o.other.Add(1)
		}
	}
	return o.Store.RecordReading(ctx, r)
}

// The store refuses one session's departure again and again: another
// session is written all the same.
func TestARefusedDepartureHoldsBackOnlyItsSession(t *testing.T) {
	r := newRig(t, t.TempDir(), Options{SourceEnd: atEnd, Retry: time.Millisecond * 10})
	defer r.close()
	r.session("s1", "codex", "/w", 4)
	publishCodex(r, "s1", "A", 0)
	r.term.Attach(nil)
	r.session("s2", "codex", "/w2", 7)
	for s, n := range map[string]string{"s1": "B", "s2": "D"} {
		r.term.Published(engine.Published{Session: s, Adapter: "codex", Conversation: n, Named: true, Mapped: true, Status: &harness.StatusBlock{Model: "m"}})
	}
	spy := &refuseLeave{Store: r.st}
	spy.blocked.Store(true)
	r.term.Attach(spy)
	for i := 0; i < 100 && spy.retries.Load() < 6; i++ {
		time.Sleep(10 * time.Millisecond)
	}
	tries, other := spy.retries.Load(), spy.other.Load()
	spy.blocked.Store(false)
	r.flush()
	if tries < 6 {
		t.Fatal("setup", tries)
	}
	if other == 0 {
		t.Fatalf("after %d rejected departures s2 untouched, after release writes=%d", tries, spy.other.Load())
	}
}
