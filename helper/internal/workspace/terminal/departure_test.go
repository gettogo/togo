package terminal

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/engine"
	"github.com/gettogo/togo/helper/internal/workspace/store"
)

// refuseLeft refuses, as invalid, every reading that takes one
// conversation offline.
type refuseLeft struct {
	*store.Store
	left    string
	refused atomic.Int32
}

func (o *refuseLeft) RecordReading(ctx context.Context, r store.Reading) error {
	if u := r.Conversation; u != nil && r.ConversationID == o.left && u.Availability == "offline" {
		o.refused.Add(1)
		return fmt.Errorf("refused: %w", store.ErrInvalid)
	}
	return o.Store.RecordReading(ctx, r)
}

// The store refuses, as invalid, every write of the conversation the chat
// left. Nothing waits for it: the next one's arrival takes it offline and
// closes its question, and each refused reading is said once in the log,
// never tried again.
func TestARefusedDepartureIsWrittenAlone(t *testing.T) {
	l, items := liveTurn()
	r := newRig(t, t.TempDir(), Options{Waiting: l.waiting, SourceEnd: atEnd, Retry: 5 * time.Millisecond})
	defer r.close()
	r.session("s1", "codex", "/w", 4)
	publishCodex(r, "s1", "n", 0, items...)
	left := ConversationID(host, "s1", "n")
	spy := &refuseLeft{Store: r.st, left: left}
	r.term.Attach(spy)
	l.set(true, engine.Waiting{Session: "s1", Conversation: "n2", Named: true})
	publishCodex(r, "s1", "n2", 0, harness.Item{ID: "u2", Kind: harness.KindUser, At: t0, User: &harness.UserBody{Text: "next", Source: "desk"}})
	got := conversationsOf(t, r)
	if got[left] != "offline" || got[ConversationID(host, "s1", "n2")] != "online" || spy.refused.Load() == 0 {
		t.Fatalf("after a refused write of the one that left: %v (refused %d)", got, spy.refused.Load())
	}
	for _, q := range read(t, r.st).requests {
		if q.ConversationID == left && q.State == "open" {
			t.Fatalf("the question of the one that left is still open: %+v", q)
		}
	}
	n := 0
	r.mu.Lock()
	logs := slices.Clone(r.logs)
	r.mu.Unlock()
	for _, line := range logs {
		if strings.Contains(line, "refused a reading") {
			n++
		}
	}
	if n == 0 || int32(n) != spy.refused.Load() {
		t.Fatalf("%d refusals logged %d times, want once each", spy.refused.Load(), n)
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
