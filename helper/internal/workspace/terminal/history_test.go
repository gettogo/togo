package terminal

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/e2e/support"
	"github.com/gettogo/togo/helper/internal/harness/engine"
	"github.com/gettogo/togo/helper/internal/harness/sessiongen"
	"github.com/gettogo/togo/helper/internal/wire"
	"github.com/gettogo/togo/helper/internal/wire/workspace"
	"github.com/gettogo/togo/helper/internal/workspace/store"
)

// written keeps, in order, what each reading the store took said of the
// conversation's history and how many entries it carried.
type written struct {
	*store.Store
	mu   sync.Mutex
	seen []wrote
}

type wrote struct {
	conv, history, reason string
	entries               int
}

func (w *written) RecordReading(ctx context.Context, r store.Reading) error {
	err := w.Store.RecordReading(ctx, r)
	if err == nil {
		x := wrote{conv: r.ConversationID, entries: len(r.Messages)}
		if r.Conversation != nil {
			x.history, x.reason = r.Conversation.History, r.Conversation.HistoryReason
		}
		w.mu.Lock()
		w.seen = append(w.seen, x)
		w.mu.Unlock()
	}
	return err
}

// old is n entries of a conversation's past, as the engine publishes them
// while it reads it.
func old(n int, from int) []harness.Item {
	var out []harness.Item
	for i := 0; i < n; i++ {
		out = append(out, harness.Item{ID: fmt.Sprint("m", from+i), Kind: harness.KindAssistant, At: t0.Add(time.Duration(from+i) * time.Second),
			Assistant: &harness.TextBody{Text: fmt.Sprint("earlier ", from+i)}})
	}
	return out
}

func loading(session string, items ...harness.Item) engine.Published {
	return engine.Published{Session: session, Adapter: "pi", Conversation: "n1", Named: true, Mapped: true, Restoring: true,
		Items: items, History: engine.HistoryLoading}
}

// The record says complete only in the reading that holds the last entry
// read, never before; a history that cannot be read says why, and is
// complete once it is read.
func TestHistoryIsCompleteOnlyOnceRecorded(t *testing.T) {
	r := newRig(t, t.TempDir(), Options{Page: 3})
	defer r.close()
	w := &written{Store: r.st}
	r.term.Attach(w)
	r.session("s1", "pi", "/w", 10)
	r.term.Published(loading("s1"))
	for i := 0; i < 30; i += 5 {
		r.term.Published(loading("s1", old(5, i)...))
	}
	r.term.Published(engine.Published{Session: "s1", Adapter: "pi", Conversation: "n1", Named: true, History: engine.HistoryComplete})
	r.flush()
	id := ConversationID(host, "s1", "n1")
	entries, said := 0, false
	w.mu.Lock()
	for i, x := range w.seen {
		if x.conv != id {
			continue
		}
		entries += x.entries
		if x.history == engine.HistoryComplete && !said {
			said = true
			if entries != 30 {
				t.Fatalf("reading %d says complete with %d of 30 entries recorded", i, entries)
			}
		}
		if !said && x.history != "" && x.history != engine.HistoryLoading {
			t.Fatalf("reading %d says %q before the history was read", i, x.history)
		}
	}
	w.mu.Unlock()
	st := read(t, r.st)
	if c := st.convs[id]; !said || c.History != engine.HistoryComplete || len(st.messages[id]) != 30 {
		t.Fatalf("history %q, %d messages", c.History, len(st.messages[id]))
	}

	r.term.Published(engine.Published{Session: "s1", Adapter: "pi", Conversation: "n1", Named: true,
		History: engine.HistoryUnavailable, HistoryReason: "the agent's records could not be read"})
	r.flush()
	if c := read(t, r.st).convs[id]; c.History != engine.HistoryUnavailable || c.HistoryReason == "" {
		t.Fatalf("history %q (%q), want unavailable with a reason", c.History, c.HistoryReason)
	}
	r.term.Published(engine.Published{Session: "s1", Adapter: "pi", Conversation: "n1", Named: true, History: engine.HistoryComplete})
	r.flush()
	if c := read(t, r.st).convs[id]; c.History != engine.HistoryComplete || c.HistoryReason != "" {
		t.Fatalf("history %q (%q), want complete once read", c.History, c.HistoryReason)
	}

	// Read again, cut at the replay's bound: partial, and only once the
	// last entry read is recorded.
	w.mu.Lock()
	w.seen = nil
	w.mu.Unlock()
	r.term.Published(loading("s1", old(10, 30)...))
	r.term.Published(engine.Published{Session: "s1", Adapter: "pi", Conversation: "n1", Named: true, History: engine.HistoryPartial})
	r.flush()
	entries = 0
	w.mu.Lock()
	for i, x := range w.seen {
		entries += x.entries
		if x.history == engine.HistoryPartial && entries != 10 {
			t.Fatalf("reading %d says partial with %d of 10 entries recorded", i, entries)
		}
	}
	w.mu.Unlock()
	if c := read(t, r.st).convs[id]; c.History != engine.HistoryPartial || c.HistoryReason != "" {
		t.Fatalf("history %q (%q), want partial", c.History, c.HistoryReason)
	}
}

// A session Togo manages appears at once with the approval it waits on,
// before the engine serves it; while its history is read the request
// stays one, under its id, and the history ends complete.
func TestApprovalOpenWhileHistoryLoads(t *testing.T) {
	var mu sync.Mutex
	served := false
	a := wire.Approval{RequestID: "a1", Title: "Run the tests?", Agent: "pi", Source: wire.SourceHook, CreatedAt: t0,
		Options: []wire.Option{{N: 1, Label: "Yes"}, {N: 2, Label: "No"}}}
	item := harness.Item{ID: "approval-a1", Kind: harness.KindApproval, At: t0, Approval: &harness.ApprovalBody{RequestID: "a1"}}
	r := newRig(t, t.TempDir(), Options{Page: 4,
		Sessions: func(context.Context) ([]string, error) { return []string{"s1"}, nil },
		Pending:  func(string) ([]wire.Approval, bool) { return []wire.Approval{a}, true },
		Approval: func(_, id string) (wire.Approval, bool) { return a, id == "a1" },
		Waiting: func(string) (engine.Waiting, bool) {
			mu.Lock()
			defer mu.Unlock()
			if !served {
				return engine.Waiting{}, false
			}
			return engine.Waiting{Session: "s1", Conversation: "n1", Named: true,
				Requests: []engine.WaitingRequest{{ID: "a1", Approval: &a, Item: item}}}, true
		},
	})
	defer r.close()
	r.session("s1", "pi", "/w", 10)
	open := func(st state) []*workspace.Request {
		var out []*workspace.Request
		for _, q := range st.requests {
			if q.State == "open" {
				out = append(out, q)
			}
		}
		return out
	}
	var first *workspace.Request
	for deadline := time.Now().Add(5 * time.Second); first == nil; time.Sleep(5 * time.Millisecond) {
		r.flush()
		st := read(t, r.st)
		if q := open(st); len(q) == 1 && st.convs[q[0].ConversationID].History == engine.HistoryLoading {
			first = q[0]
		} else if time.Now().After(deadline) {
			t.Fatalf("before the engine serves the session: %d open requests, %d conversations", len(q), len(st.convs))
		}
	}
	mu.Lock()
	served = true
	mu.Unlock()
	r.term.Published(loading("s1"))
	for i := 0; i < 40; i += 10 {
		r.term.Published(loading("s1", old(10, i)...))
		r.flush()
		if q := open(read(t, r.st)); len(q) != 1 || q[0].ID != first.ID {
			t.Fatalf("while loading %d requests are open, want %s alone", len(q), first.ID)
		}
	}
	r.term.Published(engine.Published{Session: "s1", Adapter: "pi", Conversation: "n1", Named: true, History: engine.HistoryComplete})
	r.flush()
	st := read(t, r.st)
	q := open(st)
	if len(q) != 1 || q[0].ID != first.ID || q[0].ConversationID != first.ConversationID {
		t.Fatalf("after the history: %d open requests, want %s alone in %s", len(q), first.ID, first.ConversationID)
	}
	if c := st.convs[first.ConversationID]; c.History != engine.HistoryComplete || len(st.messages[c.ID]) < 40 {
		t.Fatalf("history %q with %d messages", c.History, len(st.messages[c.ID]))
	}
}

// stalling stops answering after left readings, as a helper killed in the
// middle of an import does: what it took stays, the rest never arrives.
type stalling struct {
	*store.Store
	mu   sync.Mutex
	left int
}

func (s *stalling) RecordReading(ctx context.Context, r store.Reading) error {
	s.mu.Lock()
	stop := s.left == 0
	if !stop {
		s.left--
	}
	s.mu.Unlock()
	if stop {
		<-ctx.Done()
		return ctx.Err()
	}
	return s.Store.RecordReading(ctx, r)
}

func (s *stalling) stalled() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.left == 0
}

// A helper stopped while a long history is being recorded, and started
// again, ends with every entry once and in the agent's order, and the
// history complete.
func TestRestartWhileHistoryLoads(t *testing.T) {
	dir := t.TempDir()
	r := newRig(t, dir, Options{Page: 3})
	stall := &stalling{Store: r.st, left: 6}
	r.term.Attach(stall)
	piTurns := piTurns
	for i := 0; i < 15; i++ {
		piTurns = append(piTurns, sessiongen.Turn{Say: 20})
	}
	er := piRigTurns(t, r.term, piTurns)
	for deadline := time.Now().Add(20 * time.Second); !stall.stalled(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the import never got under way")
		}
	}
	er.Stop()
	r.close()
	r = newRig(t, dir, Options{Page: 3})
	defer r.close()
	cut := read(t, r.st)
	var conv string
	for id, c := range cut.convs {
		conv = id
		if c.History == engine.HistoryComplete {
			t.Fatalf("history complete with %d messages recorded when the helper stopped", len(cut.messages[id]))
		}
	}
	if len(cut.convs) != 1 || len(cut.messages[conv]) == 0 {
		t.Fatalf("%d conversations, %d messages when the helper stopped: the import was not cut", len(cut.convs), len(cut.messages[conv]))
	}

	er.Opt.Observer = r.term
	er.Start()
	want := chatOf(support.SettleUntil(er, len(piTurns)))
	var st state
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		r.flush()
		if st = read(t, r.st); st.convs[conv] != nil && st.convs[conv].History == engine.HistoryComplete {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the history never became complete after the restart")
		}
	}
	var got []string
	seen := map[string]bool{}
	for _, m := range st.messages[conv] {
		if m.Item == nil {
			continue
		}
		if seen[m.Item.ID] {
			t.Fatalf("entry %s twice", m.Item.ID)
		}
		seen[m.Item.ID] = true
		got = append(got, m.Item.ID)
	}
	var order []string
	for _, s := range want {
		if s.kind != harness.KindTurn {
			order = append(order, s.id)
		}
	}
	if fmt.Sprint(got) != fmt.Sprint(order) {
		t.Fatalf("recorded %d entries %v, the chat has %d %v", len(got), got, len(order), order)
	}
}

// modelHistoryAgrees checks the model's history: while the engine reads
// the chat's past, the conversation the session shows never says it is
// complete; once read, it does.
func modelHistoryAgrees(r *rig, w *world, st state, fail func(string, ...any)) {
	w.mu.Lock()
	history, session, justRead := w.history, w.current, w.justRead
	w.mu.Unlock()
	shown := r.shown(session)
	for c := st.convs[shown]; c != nil && c.SupersededBy != ""; c = st.convs[shown] {
		shown = c.SupersededBy // the store writes what is read of it there
	}
	if shown == "" || st.convs[shown] == nil {
		return
	}
	switch got := st.convs[shown].History; {
	case history == engine.HistoryLoading && got == engine.HistoryComplete:
		fail("conversation %s says complete while its history is loading", shown)
	case justRead && got != history:
		fail("conversation %s says %q once its history was read", shown, got)
	}
}

// After a restart the conversations the record has online in a listed
// session say loading until the engine reads them, and nothing else of
// them changes meanwhile: which one the chat shows is not decided.
func TestRecordedConversationsLoadAfterARestart(t *testing.T) {
	dir := t.TempDir()
	opt := Options{Describe: describe("pi", false), Sessions: func(context.Context) ([]string, error) { return []string{"s1"}, nil },
		Pending: func(string) ([]wire.Approval, bool) { return nil, true }}
	r := newRig(t, dir, opt)
	r.session("s1", "pi", "/w", 4)
	named := engine.Published{Session: "s1", Adapter: "pi", Conversation: "n1", Named: true, Mapped: true,
		Items: old(3, 0), History: engine.HistoryComplete}
	r.term.Published(named)
	r.flush()
	id, err := r.st.ConversationByNative(t.Context(), "pi", "n1", "s1")
	if err != nil {
		t.Fatal(err)
	}
	// What it offers is written once the session was described, which can
	// come after its history.
	before := read(t, r.st).convs[id]
	for deadline := time.Now().Add(5 * time.Second); len(before.Actions) == 0; before = read(t, r.st).convs[id] {
		if time.Now().After(deadline) {
			t.Fatal("nothing was offered before the restart")
		}
		time.Sleep(5 * time.Millisecond)
		r.flush()
	}
	if before.History != engine.HistoryComplete {
		t.Fatalf("history %q before the restart", before.History)
	}
	r.close()
	r = newRig(t, dir, opt)
	defer func() { r.close() }()
	r.session("s1", "pi", "/w", 4)
	var after *workspace.Conversation
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		r.flush()
		if after = read(t, r.st).convs[id]; after.History == engine.HistoryLoading {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("history %q after the restart, want loading", after.History)
		}
	}
	if after.Availability != before.Availability || after.Generation != before.Generation || after.Title != before.Title ||
		fmt.Sprint(after.Actions) != fmt.Sprint(before.Actions) {
		t.Fatalf("the conversation changed while not placed: %+v, was %+v", after, before)
	}
	// Nothing serves it yet, so a stop waits for it rather than being
	// refused for good.
	if _, err := r.term.Bind(t.Context(), id); !errors.Is(err, ErrUnknown) {
		t.Fatalf("bound while not placed: %v", err)
	}
	named.Restoring = true
	r.term.Published(named)
	r.flush()
	if b, err := r.term.Bind(t.Context(), id); err != nil || b.SessionID != "s1" {
		t.Fatalf("not bound once shown: %+v %v", b, err)
	}
	if c := read(t, r.st).convs[id]; c.History != engine.HistoryComplete {
		t.Fatalf("history %q once read again", c.History)
	}
}

// A conversation the record holds partial, left after a restart for one
// resumed meanwhile, keeps partial: nothing more of it was read.
func TestALeftConversationKeepsItsRecordedHistory(t *testing.T) {
	dir := t.TempDir()
	opt := Options{Describe: describe("pi", false), Sessions: func(context.Context) ([]string, error) { return []string{"s1"}, nil },
		Pending: func(string) ([]wire.Approval, bool) { return nil, true }}
	r := newRig(t, dir, opt)
	r.session("s1", "pi", "/w", 4)
	r.term.Published(engine.Published{Session: "s1", Adapter: "pi", Conversation: "a", Named: true, Mapped: true,
		Items: old(3, 0), History: engine.HistoryPartial})
	r.flush()
	a, err := r.st.ConversationByNative(t.Context(), "pi", "a", "s1")
	if err != nil {
		t.Fatal(err)
	}
	r.close()
	r = newRig(t, dir, opt)
	defer func() { r.close() }()
	r.session("s1", "pi", "/w", 4)
	for deadline := time.Now().Add(5 * time.Second); read(t, r.st).convs[a].History != engine.HistoryLoading; time.Sleep(5 * time.Millisecond) {
		if r.flush(); time.Now().After(deadline) {
			t.Fatal("the recorded conversation never said loading")
		}
	}
	r.term.Published(engine.Published{Session: "s1", Adapter: "pi", Conversation: "b", Named: true, Mapped: true,
		Items: old(2, 10), History: engine.HistoryComplete})
	r.flush()
	if c := read(t, r.st).convs[a]; c.Availability != "offline" || c.History != engine.HistoryPartial {
		t.Fatalf("the conversation left is %s and %q, want offline and partial", c.Availability, c.History)
	}
}

// Entries not taken in are charged to the conversation their batch goes
// to, not to the one the session shows once the inbox is read.
func TestALossIsChargedToItsConversation(t *testing.T) {
	r := newRig(t, t.TempDir(), Options{MaxInbox: 5})
	defer r.close()
	r.session("s1", "pi", "/w", 4)
	held, go_ := make(chan struct{}), make(chan struct{})
	if err := r.term.ask(t.Context(), func() { close(held); <-go_ }); err != nil {
		t.Fatal(err)
	}
	<-held
	r.term.Published(engine.Published{Session: "s1", Adapter: "pi", Conversation: "a", Named: true, Mapped: true,
		Items: old(20, 0), History: engine.HistoryComplete})
	r.term.Published(engine.Published{Session: "s1", Adapter: "pi", Conversation: "b", Named: true, Mapped: true, Generation: 1,
		Items: old(1, 50), History: engine.HistoryComplete})
	close(go_)
	r.flush()
	st := read(t, r.st)
	if c := st.convs[ConversationID(host, "s1", "a")]; c == nil || c.History != engine.HistoryUnavailable {
		t.Fatalf("the conversation with the gap: %+v", c)
	}
	if c := st.convs[ConversationID(host, "s1", "b")]; c == nil || c.History != engine.HistoryComplete {
		t.Fatalf("the conversation without a gap: %+v", c)
	}
}
