package generic

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/engine"
	"github.com/gettogo/togo/helper/internal/harness/enginetest"
	"github.com/gettogo/togo/helper/internal/harness/spec"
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

// lateSource names the agents whose source is found only after the start,
// with the reason: until then nothing is there to read, and the history
// goes back to loading once it is found (allowed by the contract).
var lateSource = map[string]string{
	"vibe": "its journal is found by a guess a moment after the start",
}

// feedGate holds every feed's runner back until opened, and notes the
// kinds of the feeds it held.
type feedGate struct {
	mu    sync.Mutex
	open  chan struct{}
	kinds map[string]bool
	// w is what the engine published; from is how much of it there was
	// when the first feed with a past of its own was held (lateSource).
	w    *historyWatch
	from int
}

func (g *feedGate) before(ctx context.Context, _, _, kind string) {
	g.mu.Lock()
	if past(kind) && g.from < 0 {
		g.w.mu.Lock()
		g.from = len(g.w.seen)
		g.w.mu.Unlock()
	}
	g.kinds[kind] = true
	open := g.open
	g.mu.Unlock()
	select {
	case <-open:
	case <-ctx.Done():
	}
}

// readsPast reports whether a held feed reads a past of its own: hooks
// are replayed by the engine, and a status line or command holds none.
func (g *feedGate) readsPast() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	for k := range g.kinds {
		if past(k) {
			return true
		}
	}
	return false
}

func past(kind string) bool {
	switch kind {
	case spec.KindHook, spec.KindStatusline, spec.KindStatic, spec.KindCLI:
		return false
	}
	return true
}

// For every agent: while its sources are held back after a restart,
// nothing says the history is complete or partial; that is said only
// once they deliver. Complete is never said by default. An app-server
// agent is also held with no thread saved as followed: what it lists and
// joins is its first read all the same.
func TestHistoryIsLoadingWhileSourcesAreHeld(t *testing.T) {
	agents := append(profiles(t), "codex, nothing followed")
	for _, agent := range agents {
		forget := strings.HasSuffix(agent, ", nothing followed")
		agent := strings.TrimSuffix(agent, ", nothing followed")
		name := agent
		if forget {
			name += ", nothing followed"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := &historyWatch{}
			g := &feedGate{open: make(chan struct{}), kinds: map[string]bool{}, w: w, from: -1}
			close(g.open)
			lv := start(t, agent, func(o *enginetest.Options) { o.Observer, o.BeforeFeed = w, g.before })
			lv.idle()
			quiet(lv.r)
			w.take()
			g.mu.Lock()
			g.open, g.kinds, g.from = make(chan struct{}), map[string]bool{}, -1
			g.mu.Unlock()
			lv.r.Stop()
			if forget {
				followed, _ := filepath.Glob(filepath.Join(lv.r.TogoHome, "run", "follow-"+lv.r.ID+".*"))
				for _, f := range followed {
					os.Remove(f)
				}
			}
			lv.r.Start()
			time.Sleep(1500 * time.Millisecond)
			held := w.take()
			if !g.readsPast() {
				t.Skip("no feed of its own reads a past: hooks are replayed by the engine")
			}
			from := 0
			if _, ok := lateSource[agent]; ok {
				g.mu.Lock()
				from = g.from
				g.mu.Unlock()
			}
			for i, s := range held[from:] {
				if s.history != engine.HistoryLoading && s.history != engine.HistoryUnavailable {
					t.Fatalf("batch %d says %q while every source is held", i, s.history)
				}
			}
			g.mu.Lock()
			close(g.open)
			g.mu.Unlock()
			eventually(t, 30*time.Second, "the history to be read once its sources deliver", func() bool {
				if held = append(held, w.take()...); len(held) == 0 {
					return false
				}
				last := held[len(held)-1].history
				return last == engine.HistoryComplete || last == engine.HistoryPartial
			})
		})
	}
}

// last is the history the engine said last.
func (w *historyWatch) last() (string, string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.seen) == 0 {
		return "", ""
	}
	s := w.seen[len(w.seen)-1]
	return s.history, s.reason
}

// An event stream that is refused, with no conversation known to read the
// past of, is not complete: it is unavailable with a reason once refusals
// go on, and complete once the stream opens. One whose server cannot be
// dialled at all is unavailable too, not loading for ever.
func TestAStreamThatNeverOpensIsNotComplete(t *testing.T) {
	for _, tc := range []struct {
		name    string
		refused bool
	}{{"refused", true}, {"not dialled", false}} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			w := &historyWatch{}
			lv := start(t, "opencode", func(o *enginetest.Options) { o.Observer = w })
			lv.idle()
			quiet(lv.r)
			api := lv.r.API()
			lv.r.Stop()
			if tc.refused {
				api.RefuseStreams(503, 1000)
			} else {
				api.Stop()
			}
			// No conversation is known to the next engine.
			os.Remove(filepath.Join(lv.r.TogoHome, "run", "harness", lv.r.ID+".conversation"))
			w.take()
			lv.r.Start()
			eventually(t, 30*time.Second, "the history to be unavailable", func() bool {
				h, why := w.last()
				return h == engine.HistoryUnavailable && why != ""
			})
			for i, s := range w.take() {
				if s.history == engine.HistoryComplete || s.history == engine.HistoryPartial {
					t.Fatalf("batch %d says %q while the stream never opened", i, s.history)
				}
			}
			if !tc.refused {
				return
			}
			api.RefuseStreams(0, 0)
			eventually(t, 30*time.Second, "the history to be complete once the stream opens", func() bool {
				h, _ := w.last()
				return h == engine.HistoryComplete
			})
		})
	}
}
