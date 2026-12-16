package engine

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"testing"

	"github.com/gettogo/togo/helper/internal/harness"
)

// An app that kept its cursor across a helper restart asks for items after
// a seq this log never reached. That cursor belongs to the previous epoch,
// so the whole log comes back instead of an empty page with "more".
func TestSinceBeyondTheLogStartsOver(t *testing.T) {
	t.Parallel()
	l := &Log{NewEpoch: func() string { return "e2" }}
	l.Append("s", []harness.Item{{ID: "a", Kind: harness.KindUser}, {ID: "b", Kind: harness.KindAssistant}})
	items, cursor, more := l.Since("s", 900, 0)
	if len(items) != 2 || cursor != 2 || more {
		t.Fatalf("Since(900) = %d items, cursor %d, more %v; want 2, 2, false", len(items), cursor, more)
	}
	if items, _, _ := l.Since("s", 2, 0); len(items) != 0 {
		t.Fatalf("Since(cursor) = %d items, want 0", len(items))
	}
}

// A full log keeps exactly what it kept before it learned to trim without
// copying: the newest items in Seq order, a revision moved to the end, and
// the highest Seq it let go of.
func TestAFullLogKeepsTheNewestItems(t *testing.T) {
	t.Parallel()
	rng := rand.New(rand.NewPCG(1, 2))
	l := &Log{Max: 50}
	var want []harness.Item
	var seq, discarded int64
	for round := 0; round < 3000; round++ {
		var batch []harness.Item
		for range 1 + rng.IntN(4) {
			batch = append(batch, harness.Item{ID: fmt.Sprintf("i%d", rng.IntN(120)), Kind: harness.KindAssistant})
		}
		got := l.Append("s", batch)
		for i, it := range batch {
			want = slices.DeleteFunc(want, func(w harness.Item) bool { return w.ID == it.ID })
			seq++
			it.Seq = seq
			want = append(want, it)
			if got[i].Seq != seq || got[i].ID != it.ID {
				t.Fatalf("round %d: appended %+v, want %+v", round, got[i], it)
			}
		}
		if n := len(want) - 50; n > 0 {
			discarded = max(discarded, want[n-1].Seq)
			want = want[n:]
		}
		have, cursor, _ := l.Since("s", 0, 0)
		if !slices.EqualFunc(have, want, func(a, b harness.Item) bool { return a.ID == b.ID && a.Seq == b.Seq }) || cursor != seq {
			t.Fatalf("round %d: log holds %v, want %v", round, have, want)
		}
		if f := l.RetentionFloor("s"); f != discarded {
			t.Fatalf("round %d: retention floor %d, want %d", round, f, discarded)
		}
	}
}

// A history replayed into a full log: each item past the bound used to
// copy the whole log.
func BenchmarkAppendToAFullLog(b *testing.B) {
	items := make([]harness.Item, 6000)
	for i := range items {
		items[i] = harness.Item{ID: fmt.Sprintf("i%d", i), Kind: harness.KindAssistant}
	}
	b.ReportAllocs()
	for b.Loop() {
		l := &Log{}
		for i := range items {
			l.Append("s", items[i:i+1])
			if i%3 == 0 {
				// A streamed message revised in place.
				l.Append("s", items[i:i+1])
			}
		}
	}
}
