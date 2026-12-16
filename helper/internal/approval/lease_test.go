package approval

import (
	"context"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/detect"
	"github.com/gettogo/togo/helper/internal/panelock"
	"github.com/gettogo/togo/helper/internal/wire"
)

// Drive the real answer under an outer lease. Release on timeout so even
// a regression does not leave the test process holding the pane.
func underLease(t *testing.T, id string, answer func(context.Context) error) error {
	t.Helper()
	ctx, release, err := panelock.Acquire(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	done := make(chan error, 1)
	go func() { done <- answer(ctx) }()
	select {
	case err := <-done:
		if _, unlock, ok := panelock.TryAcquire(context.Background(), id); ok {
			unlock()
			t.Fatal("answer released its caller's lease")
		}
		return err
	case <-time.After(time.Second):
		release()
		<-done
		t.Fatal("answer deadlocked on its caller's pane")
		return nil
	}
}

type renewalPane struct {
	fakeTmux
	captures int
	change   bool
}

func (p *renewalPane) CapturePane(context.Context, string) (string, error) {
	p.captures++
	if len(p.sent) > 0 {
		return "", nil
	}
	if p.change && p.captures > 1 {
		return "some other prompt", nil
	}
	return menu, nil
}

func TestAnswerRechecksAfterRenewalUnderTheCallersLease(t *testing.T) {
	for _, change := range []bool{false, true} {
		const id = "s_leasecheck"
		clock := &stepClock{t: fixedClock()}
		pane := &renewalPane{change: change}
		st := New(Config{Tmux: pane, Pub: &fakePub{}, Clock: clock.now, TTL: time.Hour})
		p, _ := detect.Detect(menu)
		st.PromptSeen(context.Background(), id, p)
		a := st.Pending(id)[0]
		clock.add(time.Hour + time.Second)
		err := underLease(t, id, func(ctx context.Context) error { return st.Answer(ctx, a.RequestID, "approve", wire.ByPhone) })
		if pane.captures < 2 || (err != nil) != change || (len(pane.sent) == 0) != change {
			t.Fatalf("changed %v: captures %d, sent %v, err %v", change, pane.captures, pane.sent, err)
		}
	}
}

func TestAnswerAskUnderTheCallersLease(t *testing.T) {
	fastAsk(t)
	sim := newSim(simQ{"Which color?", false, []string{"Red", "Blue"}})
	st := New(Config{Tmux: sim, Pub: &fakePub{}})
	err := underLease(t, sess, func(ctx context.Context) error {
		return st.AnswerAsk(ctx, sess, []AskAnswer{{Prompt: "Which color?", Labels: []string{"Red"}}})
	})
	if err != nil || !sim.closed {
		t.Fatalf("closed %v: %v", sim.closed, err)
	}
}

func TestAStoppedLeaseCannotAnswer(t *testing.T) {
	const id = "s_leasestop1"
	pane := &fakeTmux{screen: menu}
	st := New(Config{Tmux: pane, Pub: &fakePub{}})
	p, _ := detect.Detect(menu)
	st.PromptSeen(context.Background(), id, p)
	a := st.Pending(id)[0]
	err := underLease(t, id, func(ctx context.Context) error {
		panelock.Stop(id)
		return st.Answer(ctx, a.RequestID, "approve", wire.ByPhone)
	})
	if err == nil || len(pane.sent) > 0 {
		t.Fatalf("sent %v: %v", pane.sent, err)
	}
}

// A Stop can arrive between the arrow keys and confirmation. The old
// sequence must not press Enter even if the same menu is still visible.
type stopAfterMove struct{ arrowMenu }

func (m *stopAfterMove) SendKeys(ctx context.Context, target string, literal bool, keys ...string) error {
	err := m.arrowMenu.SendKeys(ctx, target, literal, keys...)
	panelock.Stop(sess)
	return err
}

func TestStopBetweenSelectionAndConfirmation(t *testing.T) {
	fastAnswer(t)
	m := &stopAfterMove{}
	st := New(Config{Tmux: m, Pub: &fakePub{}})
	screen, _ := m.CapturePane(context.Background(), "")
	p, _ := detect.Detect(screen)
	st.PromptSeen(context.Background(), sess, p)
	id := st.Pending(sess)[0].RequestID
	err := underLease(t, sess, func(ctx context.Context) error { return st.Answer(ctx, id, "deny", wire.ByPhone) })
	if err == nil || m.gone || len(m.sent) != 1 || len(st.Pending(sess)) != 1 {
		t.Fatalf("answer after stop: keys %v, closed %v, error %v", m.sent, m.gone, err)
	}
}
