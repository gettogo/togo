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
	const prompt = "Deploy the build?"
	for _, tc := range []struct {
		name, title, first, second string
		late, replaces             bool
	}{
		{"during OpenAsk", prompt, "Yes", "No", true, true},
		{"after OpenAsk", prompt, "Yes", "No", false, true},
		{"same options and old prompt in scrollback", "Delete the file?", "Yes", "No", true, false},
		{"same title with different choices", prompt, "Retry", "Cancel", false, false},
		{"same choices in a different order", prompt, "No", "Yes", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const id = "s_permord3"
			ap := &takeoverAsks{
				gatedAsks: gatedAsks{opened: make(chan wire.Approval, 1), release: make(chan struct{})},
				gone:      make(chan wire.ApprovalClosedEvent, 1),
			}
			release := sync.OnceFunc(func() { close(ap.release) })
			defer release()
			e, s := questionEngine(t, id, ap)
			answering(s)
			it := pickColor()
			q := &it.Question.Questions[0]
			q.Prompt, q.Options[0].Label, q.Options[1].Label = prompt, "Yes", "No"
			s.mu.Lock()
			s.publishLocked([]harness.Item{it}, nil)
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
			if !tc.late {
				release()
				waitFor(t, func() bool {
					s.mu.Lock()
					defer s.mu.Unlock()
					return s.needs.asked["q1"] == ask.RequestID
				})
			}
			screen := wire.Approval{
				RequestID: "rq_screen", Source: wire.SourceScreen, SessionID: ptrStr(id),
				Title: tc.title, Snippet: prompt + "\n" + tc.title,
				Options: []wire.Option{{N: 1, Label: tc.first}, {N: 2, Label: tc.second}},
			}
			ap.mu.Lock()
			ap.pending = append(ap.pending, screen)
			ap.mu.Unlock()
			e.addApproval(s, screen)
			release()
			select {
			case got := <-ap.gone:
				var want string
				if tc.replaces {
					want = screen.RequestID
				}
				if got.RequestID != ask.RequestID || got.ReplacedBy != want {
					t.Fatalf("wrong takeover %+v", got)
				}
			case <-time.After(30 * time.Second):
				t.Fatal("the offered ask did not close as gone")
			}
			s.mu.Lock()
			defer s.mu.Unlock()
			if len(s.needs.offers) != 0 || len(s.needs.asked) != 0 || tc.replaces && s.needs.request["q1"] != screen.RequestID {
				t.Fatal("the offer survived the dialog taking over")
			}
		})
	}
}

func TestDialogReplacementRequiresOneUnchangedOffer(t *testing.T) {
	s := &sess{id: "s_permord4"}
	item := pickColor()
	body := *item.Question
	dialog := colorAsk
	dialog.SessionID, dialog.Source = &s.id, wire.SourceScreen
	s.needs.open = map[string]harness.QuestionBody{item.ID: body}
	s.needs.offers = map[string]*offerReservation{item.ID: {
		token: "reservation", question: "color", prompt: dialog.Title, options: []string{"Red", "Blue"},
	}}
	if owner := s.replacementOwnerLocked(dialog); owner != "" {
		t.Fatalf("dialog with an extra option took over the offer: %q", owner)
	}
	dialog.Options = dialog.Options[:2]
	if owner := s.replacementOwnerLocked(dialog); owner != item.ID {
		t.Fatalf("matching offer lost: %q", owner)
	}
	s.needs.open["duplicate"] = body
	if owner := s.replacementOwnerLocked(dialog); owner != "" {
		t.Fatalf("ambiguous prompt named owner %q", owner)
	}
	delete(s.needs.open, "duplicate")
	body.Occurrence = "reused item"
	s.needs.open[item.ID] = body
	if owner := s.replacementOwnerLocked(dialog); owner != "" {
		t.Fatalf("new occurrence took over the earlier offer: %q", owner)
	}
	body.Occurrence = ""
	body.Inspection = &wire.Inspection{Kind: wire.SubjectCommand, Source: wire.SourceHook, Text: "echo one"}
	s.needs.open[item.ID] = body
	dialog.Inspection = &wire.Inspection{Kind: wire.SubjectCommand, Source: wire.SourceDialog, Text: "echo two"}
	if owner := s.replacementOwnerLocked(dialog); owner != "" {
		t.Fatalf("different command took over the earlier offer: %q", owner)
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
