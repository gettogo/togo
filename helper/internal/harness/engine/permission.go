package engine

import (
	"context"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/inspection"
)

// A v1 answer addresses an item by id alone. If an open permission
// changes under that id a reader could still be holding the old button.
// Withdraw the offer and keep this occurrence at the terminal.
func (s *sess) inspectPermissionLocked(it *harness.Item) {
	q := it.Question
	old, open := s.needs.open[it.ID]
	if q.Inspection == nil && (q.Approve != "" || q.Deny != "") {
		q.Inspection = inspection.Missing()
	}
	if len(q.Answered) > 0 {
		return
	}
	if open && (old.Inspection != nil || q.Inspection != nil) {
		if old.Occurrence != q.Occurrence || old.Inspection == nil || q.Inspection == nil || *old.Inspection != *q.Inspection {
			s.withdrawOfferLocked(it.ID, "")
			delete(s.needs.request, it.ID)
			q.RequestID = ""
			q.Answerable = new(false)
		} else if old.Answerable != nil && !*old.Answerable {
			q.Answerable = new(false)
		}
	}
	if q.Inspection != nil && inspection.TerminalOnly(q.Inspection) {
		q.Answerable = new(false)
	}
}

// An offer can outlive both the grace timer and a delivery already on
// its way from the Watch. Never transfer it to a replacement request,
// including a plain question whose transport reused the item id.
func (o permissionOffer) matches(q harness.QuestionBody) bool {
	if o.occurrence != q.Occurrence {
		return false
	}
	if o.inspection == nil || q.Inspection == nil {
		return o.inspection == nil && q.Inspection == nil
	}
	return *o.inspection == *q.Inspection
}

func (s *sess) pinOffer(ctx context.Context, o permissionOffer) (context.Context, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if o.reservation != nil && s.needs.offers[o.item] != o.reservation {
		return ctx, false
	}
	it, ok := s.e.log.Get(s.id, o.item)
	if !ok || it.Question == nil || !o.matches(*it.Question) || len(it.Question.Answered) > 0 ||
		it.Question.Answerable != nil && !*it.Question.Answerable {
		return ctx, false
	}
	return WithQuestion(ctx, s.answerPrintLocked(it)), true
}
