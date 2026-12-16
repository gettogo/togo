package filefed

import (
	"os"
	"sync"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness/e2e/support"
	"github.com/gettogo/togo/helper/internal/harness/engine"
	"github.com/gettogo/togo/helper/internal/harness/enginetest"
	"github.com/gettogo/togo/helper/internal/harness/sessiongen"
)

// historyOf keeps how far the engine last said the history is read.
type historyOf struct {
	mu              sync.Mutex
	history, reason string
}

func (h *historyOf) Published(p engine.Published) {
	h.mu.Lock()
	if p.History != "" {
		h.history, h.reason = p.History, p.HistoryReason
	}
	h.mu.Unlock()
}

func (h *historyOf) is(history string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.history == history
}

// A Pi session whose file cannot be read says its history is unavailable,
// and why, once the reads keep failing; when the file can be read again
// the history is read and complete.
func TestUnreadableHistoryRecovers(t *testing.T) {
	t.Parallel()
	e := support.NewEnv(t, 10*time.Minute)
	l, err := sessiongen.Write(e.Home, &sessiongen.Pi{}, sessiongen.Script{Seed: 31, Start: e.Start, Cwd: e.Cwd,
		Turns: []sessiongen.Turn{{Say: 20}, {Say: 20}}})
	if err != nil {
		t.Fatal(err)
	}
	file := l.Mains[0]
	if err := os.Chmod(file, 0); err != nil {
		t.Fatal(err)
	}
	h := &historyOf{}
	r := e.RigMod(t, "pi", func(o *enginetest.Options) {
		o.PanePIDs = support.ProcsOf(t)
		o.Observer = h
	})
	support.Eventually(t, 30*time.Second, "the history to be unavailable", func() bool { return h.is(engine.HistoryUnavailable) })
	h.mu.Lock()
	reason := h.reason
	h.mu.Unlock()
	if reason == "" {
		t.Fatal("unavailable without a reason")
	}
	if err := os.Chmod(file, 0o644); err != nil {
		t.Fatal(err)
	}
	support.Eventually(t, 30*time.Second, "the history to be complete", func() bool { return h.is(engine.HistoryComplete) })
	if n := len(support.UserPrompts(support.SettleUntil(r, 2))); n != 2 {
		t.Fatalf("%d prompts once the file could be read, want 2", n)
	}
}

// A Pi session longer than a replay reads is recorded from its last
// records: everything read, and older ones in the agent's file, so its
// history is partial, not complete.
func TestACutReplayIsAPartialHistory(t *testing.T) {
	t.Parallel()
	e := support.NewEnv(t, 10*time.Minute)
	turns := make([]sessiongen.Turn, 1200)
	for i := range turns {
		turns[i] = sessiongen.Turn{Say: 3}
	}
	if _, err := sessiongen.Write(e.Home, &sessiongen.Pi{}, sessiongen.Script{Seed: 31, Start: e.Start, Cwd: e.Cwd, Turns: turns}); err != nil {
		t.Fatal(err)
	}
	h := &historyOf{}
	e.RigMod(t, "pi", func(o *enginetest.Options) {
		o.PanePIDs = support.ProcsOf(t)
		o.Observer = h
		o.NoRedact = true
	})
	support.Eventually(t, 30*time.Second, "the history to be partial", func() bool { return h.is(engine.HistoryPartial) })
}

// A session with no file yet has nothing to read: its history is complete
// at once, not loading for ever.
func TestNoFileIsAHistoryRead(t *testing.T) {
	t.Parallel()
	e := support.NewEnv(t, 10*time.Minute)
	h := &historyOf{}
	e.RigMod(t, "pi", func(o *enginetest.Options) {
		o.PanePIDs = support.ProcsOf(t)
		o.Observer = h
	})
	support.Eventually(t, 10*time.Second, "the history to be complete", func() bool { return h.is(engine.HistoryComplete) })
}
