package terminal

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/engine"
	"github.com/gettogo/togo/helper/internal/workspace/store"
)

// post publishes that a session's chat shows native, without waiting.
func post(r *rig, s, native string) {
	r.term.Published(engine.Published{Session: s, Adapter: "codex", Conversation: native, Named: true, Mapped: true,
		Status: &harness.StatusBlock{Model: "m"}})
}

// shownBy is the agent's name of each conversation the store has online
// in the session.
func shownBy(t *testing.T, st *store.Store, session string) []string {
	t.Helper()
	on, err := st.OnlineOf(context.Background(), session)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, o := range on {
		out = append(out, o.Native)
	}
	return out
}

// Two sessions exchange their chats at once: neither ever has two online,
// and neither waits on the other.
func TestTwoSessionsExchangeTheirChats(t *testing.T) {
	for i := range 20 {
		r := newRig(t, t.TempDir(), Options{SourceEnd: atEnd})
		r.session("s1", "codex", "/w", 4)
		r.session("s2", "codex", "/w", 5)
		publishCodex(r, "s1", "A", 0)
		publishCodex(r, "s2", "B", 0)
		r.term.Attach(nil)
		post(r, "s1", "B")
		post(r, "s2", "A")
		spy := &twoSessions{Store: r.st}
		r.term.Attach(spy)
		r.flush()
		spy.mu.Lock()
		twice := spy.twice
		spy.mu.Unlock()
		one, two := shownBy(t, r.st, "s1"), shownBy(t, r.st, "s2")
		r.close()
		if len(twice) > 0 || len(one) != 1 || one[0] != "B" || len(two) != 1 || two[0] != "A" {
			t.Fatalf("round %d: twice in %v, s1 shows %v, s2 shows %v", i, twice, one, two)
		}
	}
}

// crashAfter lets through only readings that take a conversation offline,
// failing the rest for now, and fails every one after the first of them:
// a helper killed after it wrote that one conversation left, before the
// next one arrived.
type crashAfter struct {
	twoSessions
	dead atomic.Bool
}

func (o *crashAfter) RecordReading(ctx context.Context, r store.Reading) error {
	if o.dead.Load() {
		return errors.New("killed")
	}
	if r.Conversation == nil || r.Conversation.Availability != "offline" {
		return errors.New("not yet")
	}
	err := o.twoSessions.RecordReading(ctx, r)
	if err == nil {
		o.dead.Store(true)
	}
	return err
}

// The helper is killed after one conversation was written as left and
// before anything else. The next one reads the record, owes what is left, and
// neither session ever has two conversations online.
func TestACrashBetweenLeavingAndArriving(t *testing.T) {
	for i := range 10 {
		dir := t.TempDir()
		r := newRig(t, dir, Options{SourceEnd: atEnd, Retry: time.Millisecond})
		r.session("s1", "codex", "/w", 4)
		r.session("s2", "codex", "/w", 5)
		publishCodex(r, "s1", "A", 0)
		publishCodex(r, "s2", "Y", 0)
		r.term.Attach(nil)
		post(r, "s1", "B")
		post(r, "s2", "A")
		spy := &crashAfter{twoSessions: twoSessions{Store: r.st}}
		r.term.Attach(spy)
		for start := time.Now(); !spy.dead.Load(); time.Sleep(time.Millisecond) {
			if time.Since(start) > 10*time.Second {
				t.Fatal("nothing was written as left")
			}
		}
		r.close()
		r = newRig(t, dir, Options{SourceEnd: atEnd})
		r.session("s1", "codex", "/w", 4)
		r.session("s2", "codex", "/w", 5)
		after := &twoSessions{Store: r.st}
		r.term.Attach(after)
		post(r, "s1", "B")
		post(r, "s2", "A")
		r.flush()
		one, two := shownBy(t, r.st, "s1"), shownBy(t, r.st, "s2")
		r.close()
		if len(spy.twice) > 0 || len(after.twice) > 0 || len(one) != 1 || one[0] != "B" || len(two) != 1 || two[0] != "A" {
			t.Fatalf("round %d: twice in %v then %v, s1 shows %v, s2 shows %v", i, spy.twice, after.twice, one, two)
		}
	}
}

// offlines notes every reading that takes a conversation offline.
type offlines struct {
	*store.Store
	mu      sync.Mutex
	offline []string
}

func (o *offlines) RecordReading(ctx context.Context, r store.Reading) error {
	if u := r.Conversation; u != nil {
		o.mu.Lock()
		if u.Availability == "offline" {
			o.offline = append(o.offline, r.ConversationID)
		}
		o.mu.Unlock()
	}
	return o.Store.RecordReading(ctx, r)
}

// The chat leaves a conversation and comes back to it before anything was
// written: it never left in the record.
func TestComingBackBeforeTheDepartureIsWritten(t *testing.T) {
	r := newRig(t, t.TempDir(), Options{SourceEnd: atEnd})
	defer r.close()
	r.session("s1", "codex", "/w", 4)
	publishCodex(r, "s1", "A", 0)
	r.term.Attach(nil)
	post(r, "s1", "B")
	post(r, "s1", "A")
	spy := &offlines{Store: r.st}
	r.term.Attach(spy)
	r.flush()
	a := ConversationID(host, "s1", "A")
	for _, id := range spy.offline {
		if id == a {
			t.Fatalf("A left in the record: %v", spy.offline)
		}
	}
	if got := shownBy(t, r.st, "s1"); len(got) != 1 || got[0] != "A" {
		t.Fatalf("s1 shows %v", got)
	}
}
