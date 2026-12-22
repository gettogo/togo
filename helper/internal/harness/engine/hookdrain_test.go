package engine

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/source"
)

// Hooks accepted while the session's feed is busy wait in its queue. The
// daemon's exit drains the bus before it stops anything (daemon/exit.go),
// and a session's feed runs on the session's own context, which only the
// engine's Stop ends, after the drain: every queued hook is in the store once Drain
// returns.
func TestDrainedHooksAreStored(t *testing.T) {
	t.Parallel()
	const id = "s_hookdrain1"
	home, togoHome := t.TempDir(), t.TempDir()
	var notes atomic.Int32
	e := storeEngine(t, home, togoHome, &notes, id)
	t.Cleanup(func() { e.Forget(id) })
	s, err := e.served(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	// Exercise the live queue here. The startup queue is covered below.
	waitFor(t, func() bool { return source.Hooks.Subscribed(id) })
	s.mu.Lock() // the feed is busy: what is delivered now waits in its queue
	for i := range 5 {
		deliver(id, turnRecord(i, harness.StateOK))
	}
	time.AfterFunc(100*time.Millisecond, s.mu.Unlock)
	if !source.Hooks.Drain(id, 5*time.Second) {
		t.Fatal("the queued hooks were not read")
	}
	raw, err := os.ReadFile(hookStorePath(togoHome, id, 1))
	if err != nil {
		t.Fatal(err)
	}
	if n := bytes.Count(raw, []byte("\n")) - 1; n != 5 {
		t.Fatalf("%d records stored after the drain, want 5:\n%s", n, raw)
	}
}

// A hook can be accepted before the session has passed its version gate.
// Hold the session lock so no reader can start until after the first
// drain check. Once a drain succeeds, a fresh helper must see the burst.
func TestDrainDuringHookStartup(t *testing.T) {
	const id = "s_startdrain"
	home, togoHome := t.TempDir(), t.TempDir()
	var notes atomic.Int32
	e := storeEngine(t, home, togoHome, &notes, id)
	t.Cleanup(func() { e.Forget(id) })
	info, err := e.cfg.Sessions.Resolve(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	s := e.track(info)
	s.mu.Lock()
	s.begin()
	for i := range 100 {
		deliver(id, turnRecord(i, harness.StateOK))
	}
	early := source.Hooks.Drain(id, 0)
	s.mu.Unlock()
	if early {
		t.Error("drained before the hook reader started")
	}
	if !source.Hooks.Drain(id, 10*time.Second) {
		t.Fatal("reader did not finish the first burst")
	}
	e.Unload(id)
	raw, err := os.ReadFile(hookStorePath(togoHome, id, 1))
	if err != nil {
		t.Fatal(err)
	}
	if n := bytes.Count(raw, []byte("\n")) - 1; n != 100 {
		t.Fatalf("stored %d of 100 records", n)
	}
	next := storeEngine(t, home, togoHome, &notes, id)
	defer next.Unload(id)
	if _, err := next.served(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	for i := range 100 {
		turn := fmt.Sprintf("t%03d", i)
		if it, ok := next.log.Get(id, turn); !ok || it.Turn == nil || it.Turn.State != harness.StateOK {
			t.Fatalf("missing turn %d after restart", i)
		}
	}
}
