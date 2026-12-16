package dispatch

import (
	"context"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
)

func TestLaneSleepsUntilSignalledOrDue(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := &Lane{wake: make(chan struct{}, 1), closed: make(chan struct{})}
		start := time.Now()
		go func() { time.Sleep(2 * time.Second); l.signal() }()
		if err := l.wait(t.Context(), laneSafety); err != nil || time.Since(start) != 2*time.Second {
			t.Fatal("a quiet lane should only wake on its own signal", err, time.Since(start))
		}
		l.signal()
		l.signal()
		if err := l.wait(t.Context(), laneSafety); err != nil || time.Since(start) != 2*time.Second {
			t.Fatal("signal during work was lost", err)
		}
		start = time.Now()
		if err := l.wait(t.Context(), laneSafety); err != nil || time.Since(start) != laneSafety {
			t.Fatal("signals should coalesce and the safety check still fire", err, time.Since(start))
		}
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if err := l.wait(ctx, laneSafety); err != context.Canceled {
			t.Fatal("did not shut down on cancellation", err)
		}
		close(l.closed)
		start = time.Now()
		if err := l.wait(t.Context(), laneSafety); err != ErrUnavailable || time.Since(start) != 0 {
			t.Fatal("handback should end the wait", err)
		}
	})
}

func TestViewerEdgesWakeAttachedLanes(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := &Lane{wake: make(chan struct{}, 1)}
		s := &Service{ctx: t.Context(), lanes: map[string]*entry{"live": {lane: l}, "attaching": {}}}
		check := func(want bool) {
			t.Helper()
			synctest.Wait()
			select {
			case <-l.wake:
				if !want || !l.recheck.Swap(false) {
					t.Fatal("unexpected wake or no new editor sample requested")
				}
			default:
				if want {
					t.Fatal("missed viewer change")
				}
			}
		}
		a, b := make(chan struct{}), make(chan struct{})
		s.WorkspaceOpened(a)
		check(true)
		s.WorkspaceOpened(b)
		check(false)
		close(a)
		check(false)
		close(b)
		check(true)
	})
}

type watchingRoster struct {
	*testRoster
	attached chan *Writer
}

func (r watchingRoster) Writer(_ Ready, w *Writer) func() {
	w.SetBusy(true)
	r.attached <- w
	return func() {}
}

// No viewer. No new membership. A turn finishing releases the queued head.
func TestIdleWriterWakesItsOwnQueue(t *testing.T) {
	r := newRig(t, false, nil)
	r.lane.Handback()
	f := watchingRoster{&testRoster{}, make(chan *Writer, 4)}
	b := r.bind.b
	b.ActiveRun = "turn"
	f.set(b)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	s := Start(ctx, r.db, r.Engine, f, f)
	defer s.Close()
	var w *Writer
	select {
	case w = <-f.attached:
	case <-ctx.Done():
		t.Fatal("no writer")
	}
	_, err := r.Engine.Send(ctx, harness.SendRequest{Session: r.ID, Text: "next", Mode: "queue"})
	if err != nil || len(r.Term.Submitted()) != 0 {
		t.Fatal("queue during turn", err)
	}
	f.mu.Lock()
	f.row.ActiveRun = ""
	f.mu.Unlock()
	w.SetBusy(false)
	for len(r.Term.Submitted()) == 0 && ctx.Err() == nil {
		time.Sleep(10 * time.Millisecond)
	}
	if !slices.Equal(r.Term.Submitted(), []string{"next"}) {
		t.Fatal("turn did not release the queue")
	}
}

func TestBusyChangesAreLocal(t *testing.T) {
	l := &Lane{wake: make(chan struct{}, 1)}
	other := &Lane{wake: make(chan struct{}, 1)}
	otherWriter := other.writerState("")
	for _, reason := range []string{"", unsentText} {
		w := l.writerState(reason)
		for _, busy := range []bool{true, false} {
			otherWriter.SetBusy(false)
			w.SetBusy(busy)
			if w.Busy() != busy || !l.recheck.Swap(false) || len(l.wake) != 1 || len(other.wake) != 0 {
				t.Fatal("missed busy change or woke another lane")
			}
			<-l.wake
			w.SetBusy(busy)
			if len(l.wake) != 0 {
				t.Fatal("unchanged busy state woke writer")
			}
		}
	}
}

// A desk edit does not change the roster or the transcript. With no
// workspace open the queue itself must start and sustain editor sampling.
func TestQueueFollowsDeskDraftWithoutViewer(t *testing.T) {
	r, f, s := serveRig(t)
	if err := r.Term.TypeKeys(t.Context(), r.ID, "desk draft"); err != nil {
		t.Fatal(err)
	}
	f.set(r.bind.b)
	l := waitForLane(t, s, "chat")
	if l.atAttach != unsentText {
		t.Fatal("draft missed at attachment")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	receipt, _, err := l.Submit(ctx, "user", "queued", "queue", "next")
	if err != nil || receipt.State != "accepted" {
		t.Fatal(receipt, err)
	}
	// The immediate attempt has returned. Only the drain can send it now.
	screen := r.Term.MustCapture("harness/engine/testdata/input/pi-idle.ansi")
	screen.Input = len(screen.Rows) - 4
	if len(r.Term.Submitted()) != 0 {
		t.Fatal("typed over the draft")
	}
	r.Term.Show(screen)
	for len(r.Term.Submitted()) == 0 && ctx.Err() == nil {
		time.Sleep(10 * time.Millisecond)
	}
	if !slices.Equal(r.Term.Submitted(), []string{"next"}) {
		t.Fatal("clearing the desk draft did not release the queue")
	}
}
