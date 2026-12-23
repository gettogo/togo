package engine

import (
	"context"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/wire"
)

// The two external requests have the same title and no reservation.
// The original link must still settle when the second takes its place.
func TestOnlyTheScreenRequestAtSendGetsTheAnswer(t *testing.T) {
	const id = "s_settle1"
	for name, reset := range map[string]func(*sess){
		"answer returned":   nil,
		"chat started over": func(s *sess) { s.startOverLocked("") },
		"agent exited":      func(s *sess) { s.unansweredLocked(); s.forgetQuestionsLocked() },
	} {
		t.Run(name, func(t *testing.T) {
			e, s, ap, _ := offeredColor(t, id, "screen_answer")
			link := func(req string) {
				s.mu.Lock()
				owner := s.ownerLocked(wire.Approval{RequestID: req, Source: wire.SourceScreen, Title: "Which color?"})
				s.mu.Unlock()
				if owner != "q1" {
					t.Fatalf("%s did not take the link", req)
				}
			}
			link("rq_first")
			ap.choice = func() error {
				link("rq_next")
				recordColor(s, "c2")
				if reset != nil {
					s.mu.Lock()
					reset(s)
					s.mu.Unlock()
				}
				return nil
			}
			applied(t, answerColor(t, e, id, "c2"))
			// A reset settles a recorded answer on another goroutine.
			for deadline := time.Now().Add(3 * time.Second); ap.ended("rq_first") == "" && ap.ended("rq_next") == "" && time.Now().Before(deadline); {
				time.Sleep(5 * time.Millisecond)
			}
			if first, next := ap.ended("rq_first"), ap.ended("rq_next"); first != wire.ResolutionPhone || next != "" {
				t.Fatalf("first closed as %q, next as %q", first, next)
			}
		})
	}
}

// Expiry can produce a fresh offer while the agent still owes a record.
// It stays open until that record, then leaves without taking the answer.
func TestAReofferedQuestionIsWithdrawnOnlyOnTheRecord(t *testing.T) {
	const id = "s_settle2"
	e, s, ap, first := offeredColor(t, id, "screen_answer")
	ap.choice = func() error { return nil }
	applied(t, answerColor(t, e, id, "c2"))
	ap.end(first, wire.ResolutionExpired)
	s.mu.Lock()
	s.reofferLocked("q1", first)
	s.mu.Unlock()
	var next string
	waitFor(t, func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		next = s.needs.asked["q1"]
		return next != "" && next != first
	})
	if ap.ended(next) != "" {
		t.Fatal("the second offer closed without an answer record")
	}
	recordColor(s, "c2")
	waitFor(t, func() bool { return ap.ended(next) != "" })
	if got := ap.ended(next); got != wire.ResolutionGone {
		t.Fatalf("the second offer closed as %q", got)
	}
}

type pendingPhoneOffer struct {
	sourceApprovals
	opened func(wire.Approval)
}

func (a *pendingPhoneOffer) OpenAsk(ctx context.Context, p wire.AskParams) (wire.Approval, <-chan string) {
	ask, ch := a.sourceApprovals.OpenAsk(ctx, p)
	a.opened(ask)
	return ask, ch
}

// The link and answer record arrive before OpenAsk returns. The question
// is now closed, but its offer still awaits the outcome of the answer.
func TestTheOriginalOfferCanLinkWhileTheAnswerIsInFlight(t *testing.T) {
	const id = "s_settle3"
	ap := &pendingPhoneOffer{}
	e, s := questionEngine(t, id, ap)
	answering(s)
	it := pickColor()
	o := askOffer(it)
	o.reservation = &offerReservation{token: "first", question: o.question, prompt: o.prompt, options: o.options}
	s.mu.Lock()
	// Reserve before publishing so no grace timer races this OpenAsk.
	s.needs.asked = map[string]string{it.ID: ""}
	s.needs.offers = map[string]*offerReservation{it.ID: o.reservation}
	s.publishLocked([]harness.Item{it}, nil)
	p := s.phoneTargetLocked(it.ID)
	p.sent = map[string][]string{"color": {"c2"}}
	s.phoneBeginsLocked(it.ID, p)
	s.mu.Unlock()

	var req string
	ap.opened = func(a wire.Approval) {
		req = a.RequestID
		e.addApproval(s, a)
		recordColor(s, "c2")
	}
	e.offerPermission(s, o, ap)
	if got := ap.ended(req); got != "" {
		t.Fatalf("OpenAsk returned and closed %q as %q before the answer returned", req, got)
	}
	s.phoneReturned(it.ID, p, harness.ActionResult{Result: harness.ResultApplied}, nil)
	if got := ap.ended(req); got != wire.ResolutionPhone {
		t.Fatalf("original offer %q closed as %q", req, got)
	}
}
