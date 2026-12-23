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

// doneRig is the engine and the pane watcher on one clock, twenty times as
// fast as the wall's, with an idle window of a minute.
type doneRig struct {
	t     *testing.T
	h     *harness
	r     *enginetest.Rig
	clock func() time.Time
	lines []json.RawMessage
}

func newDoneRig(t *testing.T) *doneRig {
	const fast = 20
	start := time.Now()
	clock := func() time.Time { return start.Add(time.Since(start) * fast) }
	r := enginetest.New(t, enginetest.Options{Agent: "opencode2", ID: enginetest.NewID(), Home: t.TempDir(), Cwd: t.TempDir(), Unopened: true, Scale: 1.0 / fast, Now: clock})
	h := newHarness(t)
	h.sessions[0].ID = r.ID
	h.w.now, h.w.idle = clock, time.Minute
	h.w.cfg.Status = hubOf{h, r}
	h.w.SetTurnRunning(r.Engine.TurnRunning)
	h.w.SetNeedsYou(r.Engine.NeedsYou)
	h.w.SetDoneSaid(r.Engine.DoneSaid)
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
	d := &doneRig{t: t, h: h, r: r, clock: clock}
	for _, l := range bytes.Split(raw, []byte("\n")) {
		if data, ok := bytes.CutPrefix(l, []byte("data: ")); ok {
			d.lines = append(d.lines, data)
		}
	}
	return d
}

// turn has the agent tell of its next recorded turn, or the rest of it.
func (d *doneRig) turn() { d.through("session.execution.succeeded") }

// through has the agent tell of what was recorded up to the next event of a
// type.
func (d *doneRig) through(typ string) {
	d.t.Helper()
	for len(d.lines) > 0 {
		l := d.lines[0]
		d.lines = d.lines[1:]
		d.r.API().Append(l)
		if bytes.Contains(l, []byte(`"type": "`+typ+`"`)) {
			return
		}
	}
	d.t.Fatalf("the recording has no more %s", typ)
}

// pane lets the clock run for all, the pane drawing for the first part.
func (d *doneRig) pane(drawing, all time.Duration) {
	d.t.Helper()
	for from := d.clock(); d.clock().Sub(from) < all; time.Sleep(25 * time.Millisecond) {
		if d.clock().Sub(from) < drawing {
			if err := d.h.w.Signal(context.Background(), wire.Signal{SessionID: d.r.ID, Kind: wire.SignalOutput}); err != nil {
				d.t.Fatal(err)
			}
		}
		d.h.w.Tick(context.Background())
	}
}

// want checks how often the stream and the pane said done so far.
func (d *doneRig) want(when string, stream, pane int) {
	d.t.Helper()
	d.h.mu.Lock()
	defer d.h.mu.Unlock()
	if got := d.r.Notified(wire.LevelDone); len(got) != stream || len(d.h.events) != pane {
		d.t.Fatalf("%s: done said by the stream %+v, by the pane %+v; want %d and %d", when, got, d.h.events, stream, pane)
	}
}

// The terminal goes on drawing for half a minute after the agent's stream
// told of the turn's end. The engine says done seconds after the end and the
// pane falls silent much later, past any window that would take the two for
// one. Each turn is called done once, and the second, which follows, is too.
func TestATurnOfAStreamIsDoneOnce(t *testing.T) {
	t.Parallel()
	d := newDoneRig(t)
	d.turn()
	d.pane(30*time.Second, 2*time.Minute)
	d.want("after the first turn", 1, 0)
	d.turn()
	d.pane(30*time.Second, 2*time.Minute)
	d.want("after the second turn", 2, 0)
}

// The stream breaks off after its turn was called done and the pane went
// quiet, before the idle window is over: the silence is still of that turn.
// Once the pane works again, a turn may have passed that the stream did not
// tell of, and the silence after it is a done.
func TestALostStreamDoesNotRepeatItsLastDone(t *testing.T) {
	t.Parallel()
	d := newDoneRig(t)
	d.turn()
	d.pane(30*time.Second, 40*time.Second)
	d.want("before the stream is lost", 1, 0)
	d.r.API().RefuseStreams(503, 1000)
	d.r.API().DropStreams()
	d.pane(0, 90*time.Second)
	d.want("after the silence", 1, 0)
	d.pane(20*time.Second, 2*time.Minute)
	d.want("after work the stream did not tell of", 1, 1)
}

// The stream breaks off and comes back while the agent thinks and the pane is
// quiet for longer than the idle window. Nothing is done yet. The turn goes on
// or ends, and is called done then, once: also when its end is the first word
// of it, when the end was told while the stream was down (at the first loss,
// or at a second after the server could not answer at the first), and when the
// server never says whether the turn runs.
func TestATurnTheStreamLostTrackOfIsDoneOnceAtItsEnd(t *testing.T) {
	for _, tt := range []struct {
		name string
		// thinks: the stream is lost once while the agent thinks on, and
		// the server fails the next fails requests about the session.
		thinks bool
		fails  int
		// skip: only the end of the turn is told of what is left of it.
		// gap: what is left is told while the stream is down.
		skip, gap bool
	}{
		{name: "it goes on", thinks: true},
		{name: "it goes on, unasked", thinks: true, fails: 1000},
		{name: "its end comes first, unasked", thinks: true, fails: 1000, skip: true},
		{name: "it ended meanwhile", gap: true},
		{name: "it ended at a second loss, the first unanswered", thinks: true, fails: 1, gap: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			d := newDoneRig(t)
			d.through("session.reasoning.started")
			d.pane(10*time.Second, 15*time.Second)
			if !d.r.Engine.TurnRunning(d.r.ID) {
				t.Fatal("the turn does not run, so the test proves nothing")
			}
			if tt.thinks {
				if tt.fails > 0 {
					d.r.API().Fail("/api/session/", 500, tt.fails)
				}
				d.r.API().DropStreams()
				d.pane(0, 100*time.Second)
				d.want("while the agent thinks", 0, 0)
			}
			for tt.skip && !bytes.Contains(d.lines[0], []byte("session.execution.succeeded")) {
				d.lines = d.lines[1:]
			}
			if tt.gap {
				d.r.API().HoldStreams()
				d.r.API().DropStreams()
			}
			d.turn()
			if tt.gap {
				d.r.API().ReleaseStreams()
			}
			d.pane(5*time.Second, 2*time.Minute)
			d.want("after the end", 1, 0)
		})
	}
}
