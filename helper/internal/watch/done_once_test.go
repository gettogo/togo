package watch

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness/enginetest"
	"github.com/gettogo/togo/helper/internal/wire"
)

// hubOf gives the watcher's status to the engine, as the hub does.
type hubOf struct {
	*harness
	r *enginetest.Rig
}

func (h hubOf) SetStatus(id, status string, a *string) {
	h.harness.SetStatus(id, status, a)
	h.r.SetHubStatus(status)
}

// The engine and the pane watcher on one clock, twenty times as fast as the
// wall's: the idle window is a minute, and the terminal goes on drawing after
// the agent's stream told of the turn's end. The engine says done seconds
// after the end and the pane falls silent a minute later, past any window
// that would take the two for one. Each turn is called done once, and the
// second, which follows, is too.
func TestATurnOfAStreamIsDoneOnce(t *testing.T) {
	const fast = 20
	start := time.Now()
	clock := func() time.Time { return start.Add(time.Since(start) * fast) }
	r := enginetest.New(t, enginetest.Options{Agent: "opencode2", Home: t.TempDir(), Cwd: t.TempDir(), Unopened: true, Scale: 1.0 / fast, Now: clock})
	h := newHarness(t)
	h.sessions[0].ID = r.ID
	h.w.now, h.w.idle = clock, time.Minute
	h.w.cfg.Status = hubOf{h, r}
	h.w.SetTurnRunning(r.Engine.TurnRunning)
	h.w.SetNeedsYou(r.Engine.NeedsYou)
	h.w.SetDoneSaid(r.Engine.DoneSaid)
	done := func() int {
		h.mu.Lock()
		defer h.mu.Unlock()
		return len(h.events) + len(r.Notified(wire.LevelDone))
	}

	raw, err := os.ReadFile("../harness/adapters/opencode/testdata/v2/events.sse")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(r.API().Journal()), 0o755); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(30 * time.Second); r.API().Streams() != 1; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the agent's stream is not followed")
		}
	}
	var lines []json.RawMessage
	for _, l := range bytes.Split(raw, []byte("\n")) {
		if data, ok := bytes.CutPrefix(l, []byte("data: ")); ok {
			lines = append(lines, data)
		}
	}
	for turn := 1; turn <= 2; turn++ {
		for len(lines) > 0 {
			l := lines[0]
			lines = lines[1:]
			r.API().Append(l)
			if bytes.Contains(l, []byte("session.execution.succeeded")) {
				break
			}
		}
		// The pane draws through the turn and for half a minute after it,
		// then is silent for longer than the idle window.
		ended := clock()
		for clock().Sub(ended) < 2*time.Minute {
			if clock().Sub(ended) < 30*time.Second {
				if err := h.w.Signal(context.Background(), wire.Signal{SessionID: r.ID, Kind: wire.SignalOutput}); err != nil {
					t.Fatal(err)
				}
			}
			h.w.Tick(context.Background())
			time.Sleep(25 * time.Millisecond)
		}
		if n := done(); n != turn {
			t.Fatalf("after turn %d: done said %d times (pane %+v, stream %+v)", turn, n, h.events, r.Notified(wire.LevelDone))
		}
	}
	if len(r.Notified(wire.LevelDone)) != 2 {
		t.Errorf("the stream's word carries the reply, the pane's does not: %+v", h.events)
	}
}
