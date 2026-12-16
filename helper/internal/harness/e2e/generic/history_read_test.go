package generic

import (
	"sync"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/engine"
	"github.com/gettogo/togo/helper/internal/harness/enginetest"
)

// said is what one published batch told an observer: how far the history
// was read, and how many of the agent's entries it carried.
type said struct {
	history, reason string
	entries         int
}

// historyWatch keeps what the engine publishes, in order. It runs under
// the engine's session lock, so it only counts.
type historyWatch struct {
	mu   sync.Mutex
	seen []said
}

func (w *historyWatch) Published(p engine.Published) {
	n := 0
	if p.Mapped {
		for _, it := range p.Items {
			switch it.Kind {
			case harness.KindUser, harness.KindAssistant, harness.KindTool:
				n++
			}
		}
	}
	w.mu.Lock()
	w.seen = append(w.seen, said{p.History, p.HistoryReason, n})
	w.mu.Unlock()
}

func (w *historyWatch) take() []said {
	w.mu.Lock()
	defer w.mu.Unlock()
	out := w.seen
	w.seen = nil
	return out
}

// noReread names the agents whose chat a helper restart does not read
// again, with the reason.
var noReread = map[string]string{
	"vibe": "a journal older than the Togo session is not taken again after a restart (watchGlob)",
}

// For every agent, whatever its feeds (files, databases, hooks, an
// app-server, an event stream whose past is read apart): after a helper
// restart, the history the engine reads again is loading until its last
// old entry is published, and complete only after it.
func TestHistoryCompleteAfterTheLastOldEntry(t *testing.T) {
	for _, agent := range profiles(t) {
		t.Run(agent, func(t *testing.T) {
			t.Parallel()
			w := &historyWatch{}
			lv := start(t, agent, func(o *enginetest.Options) { o.Observer = w })
			lv.idle()
			quiet(lv.r)
			first := w.take()
			if len(first) == 0 || first[0].history != engine.HistoryLoading {
				t.Fatalf("the first batch said %+v, want loading", first[:min(1, len(first))])
			}
			lv.r.Restart()
			var seen []said
			eventually(t, 30*time.Second, "the history read again to be complete", func() bool {
				seen = append(seen, w.take()...)
				return len(seen) > 0 && seen[len(seen)-1].history == engine.HistoryComplete
			})
			quiet(lv.r)
			seen = append(seen, w.take()...)
			if seen[0].history != engine.HistoryLoading {
				t.Fatalf("after the restart the first batch said %q, want loading", seen[0].history)
			}
			// Nothing happens in the session after the restart: every entry
			// published is an old one, and goes out while loading.
			entries := 0
			for i, s := range seen {
				entries += s.entries
				if s.history == engine.HistoryUnavailable {
					t.Fatalf("batch %d says unavailable: %s", i, s.reason)
				}
				if s.entries > 0 && s.history != engine.HistoryLoading {
					t.Fatalf("batch %d carries %d old entries and says %q", i, s.entries, s.history)
				}
			}
			if why, ok := noReread[agent]; entries == 0 && !ok {
				t.Fatal("the restart published none of the agent's entries")
			} else if ok {
				t.Log(why)
			}
			if last := seen[len(seen)-1]; last.history != engine.HistoryComplete {
				t.Fatalf("the history ends %q", last.history)
			}
		})
	}
}
