package terminal

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/engine"
	"github.com/gettogo/togo/helper/internal/workspace/store"
)

// refuseBundle refuses, as invalid, every reading of a conversation going
// offline that carries anything besides the conversation itself.
type refuseBundle struct {
	*store.Store
	refused atomic.Int32
}

func (o *refuseBundle) RecordReading(ctx context.Context, r store.Reading) error {
	if r.Conversation != nil && r.Conversation.Availability == "offline" &&
		(len(r.Runs) > 0 || len(r.Requests) > 0 || len(r.Messages) > 0) {
		o.refused.Add(1)
		return fmt.Errorf("bundled with a departure: %w", store.ErrInvalid)
	}
	return o.Store.RecordReading(ctx, r)
}

// The store refuses a departure as invalid for what is bundled with it,
// again and again. The departure is said once in the log, tried again
// alone, never counted as written before it is, and then written; the
// next conversation goes online only after it.
func TestARefusedDepartureIsWrittenAlone(t *testing.T) {
	l, items := liveTurn()
	r := newRig(t, t.TempDir(), Options{Waiting: l.waiting, SourceEnd: atEnd, Retry: 5 * time.Millisecond})
	defer r.close()
	r.session("s1", "codex", "/w", 4)
	publishCodex(r, "s1", "n", 0, items...)
	spy := &refuseBundle{Store: r.st}
	r.term.Attach(spy)
	l.set(true, engine.Waiting{Session: "s1", Conversation: "n2", Named: true})
	publishCodex(r, "s1", "n2", 0, harness.Item{ID: "u2", Kind: harness.KindUser, At: t0, User: &harness.UserBody{Text: "next", Source: "desk"}})
	got := conversationsOf(t, r)
	if got[ConversationID(host, "s1", "n")] != "offline" || got[ConversationID(host, "s1", "n2")] != "online" {
		t.Fatalf("after a refused departure: %v (refused %d)", got, spy.refused.Load())
	}
	if spy.refused.Load() == 0 {
		t.Fatal("setup: nothing was refused")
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
