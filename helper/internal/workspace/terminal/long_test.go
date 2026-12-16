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

// gatedStore counts what each reading writes and can hold the writer, as
// a busy disk would.
type gatedStore struct {
	*store.Store
	mu       sync.Mutex
	gate     chan struct{}
	readings []store.Reading
}

func (g *gatedStore) RecordReading(ctx context.Context, r store.Reading) error {
	if g.gate != nil {
		select {
		case <-g.gate:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	err := g.Store.RecordReading(ctx, r)
	if err == nil {
		g.mu.Lock()
		g.readings = append(g.readings, store.Reading{ConversationID: r.ConversationID, Messages: make([]store.SourceMessage, len(r.Messages)),
			Requests: r.Requests})
		g.mu.Unlock()
	}
	return err
}

// A history of 20,000 entries goes in short readings, while the engine's
// publishing never waits for the store, and a question in another
// conversation is written before the long import ends.
func TestLongHistoryInBoundedReadings(t *testing.T) {
	const n = 20000
	dir := t.TempDir()
	st := openStore(t, dir)
	defer st.Close()
	g := &gatedStore{Store: st, gate: make(chan struct{})}
	term := New(Options{Page: 200})
	defer term.Close()
	term.Attach(g)

	text := strings.Repeat("x", 2000)
	for i := 0; i < n; i += 100 {
		items := make([]harness.Item, 0, 100)
		for j := i; j < i+100; j++ {
			items = append(items, harness.Item{ID: fmt.Sprintf("m%05d", j), Kind: harness.KindAssistant,
				At: t0.Add(time.Duration(j) * time.Millisecond), Assistant: &harness.TextBody{Text: text}})
		}
		term.Published(engine.Published{Session: "long", Adapter: "pi", Conversation: "c-long", Named: true, Mapped: true, Restoring: true, Items: items})
	}
	// The store was held the whole time, and publishing still returned:
	// it copies, it never writes.
	g.mu.Lock()
	held := len(g.readings)
	g.mu.Unlock()
	if held != 0 {
		t.Fatalf("%d readings went through a held store", held)
	}
	q := harness.Item{ID: "q1", TurnID: "t1", Kind: harness.KindQuestion, At: t0, Question: &harness.QuestionBody{
		Questions: []harness.Question{{ID: "0", Prompt: "Go on?", Options: []harness.Choice{{ID: "y", Label: "Yes"}}}}}}
	term.Published(engine.Published{Session: "other", Adapter: "codex", Conversation: "c-other", Named: true, Mapped: true, Items: []harness.Item{q}})
	close(g.gate)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if err := term.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	long := ConversationID(host, "long", "c-long")
	other := ConversationID(host, "other", "c-other")
	g.mu.Lock()
	defer g.mu.Unlock()
	total, before := 0, 0
	questionAt := -1
	for i, r := range g.readings {
		if len(r.Messages) > 200 {
			t.Fatalf("reading %d wrote %d entries", i, len(r.Messages))
		}
		if r.ConversationID == long {
			total += len(r.Messages)
			if questionAt < 0 {
				before += len(r.Messages)
			}
		}
		if r.ConversationID == other && len(r.Requests) > 0 && questionAt < 0 {
			questionAt = i
		}
	}
	if total != n {
		t.Fatalf("%d entries written, want %d", total, n)
	}
	if questionAt < 0 || before >= n/2 {
		t.Fatalf("the question waited for %d of %d entries", before, n)
	}
	// Bounded by bytes as well: 2 KB entries make far shorter readings.
	if len(g.readings) < n/130 {
		t.Fatalf("%d readings for %d entries of 2 KB", len(g.readings), n)
	}
}

// The backlog of a session is what it published and is not written yet,
// whether the worker took it in or not; other sessions do not count.
func TestBacklogCountsWhatWaitsToBeWritten(t *testing.T) {
	st := openStore(t, t.TempDir())
	defer st.Close()
	g := &gatedStore{Store: st, gate: make(chan struct{})}
	term := New(Options{Page: 200})
	defer term.Close()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	// With no store nothing is written: there is nothing to wait for.
	if _, err := term.Backlog(ctx, "long"); err == nil {
		t.Fatal("a backlog with no store attached")
	}
	term.Attach(g)
	for i := 0; i < 1000; i += 100 {
		items := make([]harness.Item, 0, 100)
		for j := i; j < i+100; j++ {
			items = append(items, harness.Item{ID: fmt.Sprintf("m%05d", j), Kind: harness.KindAssistant,
				At: t0.Add(time.Duration(j) * time.Millisecond), Assistant: &harness.TextBody{Text: "x"}})
		}
		term.Published(engine.Published{Session: "long", Adapter: "pi", Conversation: "c-long", Named: true, Mapped: true, Restoring: true, Items: items})
	}
	if n, err := term.Backlog(ctx, "long"); err != nil || n != 1000 {
		t.Fatalf("backlog with the store held = %d, %v; want 1000", n, err)
	}
	if n, _ := term.Backlog(ctx, "other"); n != 0 {
		t.Fatalf("backlog of a session that published nothing = %d", n)
	}
	close(g.gate)
	if err := term.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	if n, err := term.Backlog(ctx, "long"); err != nil || n != 0 {
		t.Fatalf("backlog once written = %d, %v; want 0", n, err)
	}
}
