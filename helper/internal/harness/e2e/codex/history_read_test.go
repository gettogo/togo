package codex

import (
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/e2e/support"
	"github.com/gettogo/togo/helper/internal/harness/engine"
	"github.com/gettogo/togo/helper/internal/harness/enginetest"
	"github.com/gettogo/togo/helper/internal/harness/sessiongen"
)

// said is what the engine told an observer, in order: how far the history
// is read, and how many of the agent's entries came with it.
type said struct {
	history string
	entries int
}

type watch struct {
	mu   sync.Mutex
	seen []said
}

func (w *watch) Published(p engine.Published) {
	n := 0
	for _, it := range p.Items {
		if it.Kind == harness.KindUser || it.Kind == harness.KindAssistant {
			n++
		}
	}
	w.mu.Lock()
	w.seen = append(w.seen, said{p.History, n})
	w.mu.Unlock()
}

func (w *watch) take() []said {
	w.mu.Lock()
	defer w.mu.Unlock()
	out := w.seen
	w.seen = nil
	return out
}

func (w *watch) last() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.seen) == 0 {
		return ""
	}
	return w.seen[len(w.seen)-1].history
}

// started is a Codex session read once, then stopped as a helper that
// exits, with the chat left closed from then on: the session is served
// only as the workspace serves it.
func started(t *testing.T) (*codexSession, *watch) {
	t.Helper()
	w := &watch{}
	c := codexStart(t, 51, func(o *enginetest.Options) { o.Observer = w }, sessiongen.Turn{Say: 20}, sessiongen.Turn{Say: 20})
	c.joined(t)
	c.r.Stop()
	c.r.Opt.NoOpen = true
	w.take()
	return c, w
}

func forgetFollowed(t *testing.T, r *enginetest.Rig) {
	t.Helper()
	files, _ := filepath.Glob(filepath.Join(r.TogoHome, "run", "follow-"+r.ID+".*"))
	for _, f := range files {
		os.Remove(f)
	}
}

// With nothing followed, a listed thread whose resume fails for a while
// keeps the history from complete until it is joined: every old entry
// comes before complete is said.
func TestCodexHistoryWaitsForTheListedJoins(t *testing.T) {
	c, w := started(t)
	forgetFollowed(t, c.r)
	c.s.Fail("thread/resume", -32600, "no rollout found", 4)
	c.r.Start()
	support.Eventually(t, 30*time.Second, "the history to be complete", func() bool { return w.last() == engine.HistoryComplete })
	entries := 0
	for i, s := range w.take() {
		entries += s.entries
		if s.entries > 0 && (s.history == engine.HistoryComplete || s.history == engine.HistoryPartial) {
			t.Fatalf("batch %d carries %d old entries and says %q", i, s.entries, s.history)
		}
	}
	if entries == 0 {
		t.Fatal("the thread was never joined")
	}
}

// A list that keeps failing after a good handshake makes the history
// unavailable, not loading for ever; it is complete once the list works.
func TestCodexListThatKeepsFailing(t *testing.T) {
	c, w := started(t)
	c.s.Fail("thread/loaded/list", -32603, "busy", 1000)
	c.r.Start()
	support.Eventually(t, 30*time.Second, "the history to be unavailable", func() bool { return w.last() == engine.HistoryUnavailable })
	c.s.Heal()
	support.Eventually(t, 30*time.Second, "the history to be complete", func() bool { return w.last() == engine.HistoryComplete })
}

// With a followed thread saved and served only through ServeRead, an
// empty list is a first read: complete, not waiting for a version 1
// chat to open. A server that cannot be dialled makes it unavailable.
func TestCodexServedWithoutAChat(t *testing.T) {
	t.Run("empty list", func(t *testing.T) {
		c, w := started(t)
		c.s.Relaunched("")
		c.r.Start()
		support.Eventually(t, 5*time.Second, "the history to be complete", func() bool { return w.last() == engine.HistoryComplete })
	})
	t.Run("not dialled", func(t *testing.T) {
		c, w := started(t)
		c.s.Close()
		c.r.Start()
		support.Eventually(t, 30*time.Second, "the history to be unavailable", func() bool { return w.last() == engine.HistoryUnavailable })
	})
}
