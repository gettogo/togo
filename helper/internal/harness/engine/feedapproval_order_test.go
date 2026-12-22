package engine

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/wire"
)

// gatedAsks is askingApprovals whose OpenAsk, once the ask is pending,
// waits for release: the store has published the open event, and the
// engine's offer has not learnt the request id yet.
type gatedAsks struct {
	askingApprovals
	opened  chan wire.Approval
	release chan struct{}
}

func (g *gatedAsks) OpenAsk(ctx context.Context, p wire.AskParams) (wire.Approval, <-chan string) {
	a, ch := g.askingApprovals.OpenAsk(ctx, p)
	g.opened <- a
	<-g.release
	return a, ch
}

type takeoverAsks struct {
	gatedAsks
	gone chan wire.ApprovalClosedEvent
}

func (a *takeoverAsks) CloseGone(id, replacedBy string) {
	a.gone <- wire.ApprovalClosedEvent{RequestID: id, ReplacedBy: replacedBy}
}

func TestScreenTakeoverNamesTheDialogEvenWhileAskOpens(t *testing.T) {
	for _, timing := range []string{"during OpenAsk", "after OpenAsk"} {
		t.Run(timing, func(t *testing.T) {
			const id = "s_permord3"
			ap := &takeoverAsks{
				gatedAsks: gatedAsks{opened: make(chan wire.Approval, 1), release: make(chan struct{})},
				gone:      make(chan wire.ApprovalClosedEvent, 1),
			}
			release := sync.OnceFunc(func() { close(ap.release) })
			defer release()
			e, s := questionEngine(t, id, ap)
			answering(s)
			s.mu.Lock()
			s.publishLocked([]harness.Item{pickColor()}, nil)
			s.mu.Unlock()
			var ask wire.Approval
			select {
			case ask = <-ap.opened:
			case <-time.After(30 * time.Second):
				t.Fatal("the question was never offered")
			}
			_, _, _, channels := ap.snapshot()
			defer close(channels[0])
			e.addApproval(s, ask)
			if timing == "after OpenAsk" {
				release()
				waitFor(t, func() bool {
					s.mu.Lock()
					defer s.mu.Unlock()
					return s.needs.asked["q1"] == ask.RequestID
				})
			}
			screen := colorAsk
			screen.Source, screen.SessionID = wire.SourceScreen, ptrStr(id)
			ap.mu.Lock()
			ap.pending = append(ap.pending, screen)
			ap.mu.Unlock()
			e.addApproval(s, screen)
			release()
			select {
			case got := <-ap.gone:
				if got.RequestID != ask.RequestID || got.ReplacedBy != screen.RequestID {
					t.Fatalf("wrong takeover %+v", got)
				}
			case <-time.After(30 * time.Second):
				t.Fatal("the offered ask did not close as gone")
			}
			s.mu.Lock()
			defer s.mu.Unlock()
			if len(s.needs.offers) != 0 || len(s.needs.asked) != 0 || s.needs.request["q1"] != screen.RequestID {
				t.Fatal("the offer survived the dialog taking over")
			}
		})
	}
}

// A question answered at the desk while the engine's offer of it opens: the
// ask's open event finds no open question to own it. The offer is the
// engine's own copy of a question that is gone, so it is not drawn as an
// approval of its own, with a Needs row, and then closed; the offer closes
// it at the desk and the chat keeps only the answered question. Found by
// the end-to-end suite on Copilot, where the card was lost at a restart.
func TestOfferAnsweredWhileOpeningIsNotDrawn(t *testing.T) {
	t.Parallel()
	const id = "s_permord1"
	ap := &gatedAsks{opened: make(chan wire.Approval, 1), release: make(chan struct{})}
	e, s := questionEngine(t, id, ap)
	answering(s)
	defer func() {
		select {
		case <-ap.release:
		default:
			close(ap.release)
		}
	}()

	s.mu.Lock()
	s.publishLocked([]harness.Item{permission("Allow shell: npm test", nil)}, nil)
	s.mu.Unlock()
	var a wire.Approval
	select {
	case a = <-ap.opened:
	case <-time.After(30 * time.Second):
		t.Fatal("the question was never offered")
	}
	// Answered at the desk, then the ask's open event is handled.
	s.mu.Lock()
	s.publishLocked([]harness.Item{permission("Allow shell: npm test", map[string][]string{"0": {"once"}})}, nil)
	s.mu.Unlock()
	e.addApproval(s, a)
	if it, ok := e.log.Get(id, "approval-"+a.RequestID); ok {
		t.Fatalf("the offer of an answered question was drawn: %+v", it.Approval)
	}
	close(ap.release)
	waitFor(t, func() bool { _, _, closed, _ := ap.snapshot(); return len(closed) == 1 && closed[0] == a.RequestID })
	if _, ok := e.log.Get(id, "approval-"+a.RequestID); ok {
		t.Fatal("the offer was drawn after it closed")
	}
	s.mu.Lock()
	left := len(s.needs.offers)
	s.mu.Unlock()
	if left != 0 {
		t.Fatalf("%d offer reservations left", left)
	}
}

// An ask of the same title that is not a dropped offer (togo ask, or the
// offer of a question still open) is drawn as before.
func TestOfferOpeningForAnOpenQuestionIsDrawn(t *testing.T) {
	t.Parallel()
	const id = "s_permord2"
	ap := &gatedAsks{opened: make(chan wire.Approval, 1), release: make(chan struct{})}
	e, s := questionEngine(t, id, ap)
	answering(s)
	defer close(ap.release)

	s.mu.Lock()
	s.publishLocked([]harness.Item{permission("Allow shell: npm test", nil)}, nil)
	s.mu.Unlock()
	var a wire.Approval
	select {
	case a = <-ap.opened:
	case <-time.After(30 * time.Second):
		t.Fatal("the question was never offered")
	}
	e.addApproval(s, a)
	it, ok := e.log.Get(id, "approval-"+a.RequestID)
	if !ok || it.Approval.Owner != "per_1~ses_1" {
		t.Fatalf("the offer of an open question = %+v %v", it.Approval, ok)
	}
}
