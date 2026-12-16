package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/anchor"
)

// Exercise the real marker: it caches positions briefly, but every mark
// still requests the cursor lines from tmux.
type restorePane struct {
	anchor.Pane
	positions, lines int
	cursor           int64
	fail             bool
}

func (p *restorePane) Position(context.Context, string) (anchor.Position, error) {
	p.positions++
	if p.fail {
		return anchor.Position{}, errors.New("pane unavailable")
	}
	return anchor.Position{CursorY: p.cursor}, nil
}
func (p *restorePane) Lines(context.Context, string, int64, int64) ([]string, error) {
	p.lines++
	return []string{"ready"}, nil
}

func TestOnePaneMarkPerRestore(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	const id = "s_replaymarks"
	pane := &restorePane{cursor: 7}
	now := time.Now().UTC()
	marker := &anchor.Marker{Home: t.TempDir(), Pane: pane, Now: func() time.Time { return now }}
	e, _ := newFake(t, id, "1.2.3", func(c *Config) { c.Marker = marker })
	s, err := e.served(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	restore := func(prefix string, n int, at time.Time) {
		t.Helper()
		rec := harness.Record{Source: "events", At: at}
		for i := range n {
			item := harness.Item{ID: fmt.Sprint(prefix, i), Kind: harness.KindAssistant, At: at, Assistant: &harness.TextBody{Text: fmt.Sprint("answer ", i)}}
			raw, err := json.Marshal(map[string]any{"items": []harness.Item{item}})
			if err != nil {
				t.Fatal(err)
			}
			rec.Replay = append(rec.Replay, raw)
		}
		s.restore(ctx, "fake.events", rec)
	}
	check := func(positions, lines int) {
		t.Helper()
		if pane.positions != positions || pane.lines != lines {
			t.Fatalf("pane reads: %d positions and %d line captures, want %d and %d", pane.positions, pane.lines, positions, lines)
		}
	}
	restore("old", 3, now.Add(-time.Hour))
	check(0, 0)
	restore("item", 32, now)
	check(1, 1)
	sub := &fakeSub{done: make(chan struct{})}
	defer close(sub.done)
	page, err := e.Open(ctx, sub, id, 0, 50)
	if err != nil || len(page.Items) != 35 || page.Cursor != 35 || page.More {
		t.Fatalf("open: %d items, cursor %d, more %v, %v", len(page.Items), page.Cursor, page.More, err)
	}
	for i, it := range page.Items {
		if i < 3 {
			if it.Anchor != nil {
				t.Fatal("anchored old history")
			}
			continue
		}
		if it.ID != fmt.Sprint("item", i-3) || it.Assistant.Text != fmt.Sprint("answer ", i-3) || it.Anchor == nil || it.Anchor.Line != 7 || it.Anchor.Needle != "ready" {
			t.Fatalf("wrong version 1 item at %d", i)
		}
	}
	pane.cursor += 3
	loc, err := e.Locate(ctx, id, *page.Items[3].Anchor)
	if err != nil || !loc.Found || loc.LinesFromBottom != 3 {
		t.Fatal(loc, err)
	}
	check(2, 2)
	// A later restore, and then a live batch, need fresh positions.
	now = now.Add(time.Second)
	restore("second", 2, now)
	check(3, 3)
	now = now.Add(time.Second)
	pane.cursor++
	s.mu.Lock()
	s.publishLocked([]harness.Item{{ID: "live", Kind: harness.KindAssistant, At: now, Assistant: &harness.TextBody{Text: "new"}}}, nil)
	s.mu.Unlock()
	check(4, 4)
	for key, line := range map[string]int64{"item0": 7, "second0": 10, "live": 11} {
		if it, ok := e.log.Get(id, key); !ok || it.Anchor == nil || it.Anchor.Line != line {
			t.Fatalf("wrong mark for %s", key)
		}
	}
	now = now.Add(time.Second)
	pane.fail = true
	restore("failed", 10, now)
	check(5, 4)
}
