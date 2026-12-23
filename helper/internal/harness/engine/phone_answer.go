package engine

import (
	"encoding/json"
	"slices"
	"strconv"
	"strings"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/wire"
)

// Who answered a question is decided once both are known: what the phone
// sent and how far it went, and what the agent recorded. Either can come
// first. The agent's record can be read while the answer is still under
// way, and an answer whose keys were never seen taken returns before the
// record says anything. Neither the order nor the moment decides: an
// answer that went out and matches the record is the phone's; one that
// did not go out, or that the record contradicts, is not.
//
// Every answer to a question item passes answerLocked, whichever way the
// adapter answers (keys, a hook, an API reply), so it is noted there.

// phoneAnswer is an answer a device sent to a question item, kept until
// the agent's record of the question is read.
type phoneAnswer struct {
	sent  map[string][]string // the values sent, by question id
	going bool                // the answer has not returned yet
	// delivered: the answer went out, confirmed or not (doubt: not seen
	// taken).
	delivered, doubt bool
	// The request and reservation at the same read as the answer pin.
	// The reservation can still be waiting for its own request ID.
	linked      string
	reservation *offerReservation
	// The agent's answer record and the offer it settles.
	record *harness.QuestionBody
	offer  string
}

// sentAnswers reads the answers an answer action carries.
func sentAnswers(raw json.RawMessage) map[string][]string {
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return nil
	}
	return answerArgs(map[string]any{"answers": v})
}

func (s *sess) phoneTargetLocked(target string) *phoneAnswer {
	return &phoneAnswer{linked: s.needs.request[target], reservation: s.needs.offers[target]}
}

// Register only once the answer has passed its checks.
func (s *sess) phoneBeginsLocked(target string, p *phoneAnswer) {
	if s.needs.phone == nil {
		s.needs.phone = map[string]*phoneAnswer{}
	}
	p.going = true
	s.needs.phone[target] = p
}

// phoneReturned notes how far answer p went, and settles its question if
// the record already came.
func (s *sess) phoneReturned(target string, p *phoneAnswer, res harness.ActionResult, err error) {
	applied := err == nil && res.Result == harness.ResultApplied
	maybe := err == nil && (res.Result == harness.ResultTyped || res.Reason == harness.ReasonDoubt)
	s.mu.Lock()
	if s.needs.phone[target] != p {
		s.mu.Unlock()
		return
	}
	p.going, p.delivered, p.doubt = false, applied || maybe, !applied
	if p.record == nil && p.delivered {
		// The record will say what was answered.
		if p.doubt && s.openCode2() {
			s.withdrawDoubtfulAnswerLocked(target, p.reservation)
		}
		s.mu.Unlock()
		// The answer lock still excludes a tap on an old notification.
		// Hold only the offer pinned before delivery, never a replacement
		// that took its link in the meantime. Publishing takes no session lock.
		if p.doubt && p.reservation != nil {
			p.reservation.hold.Hold()
		}
		return
	}
	delete(s.needs.phone, target)
	s.mu.Unlock()
	if p.record != nil {
		s.e.settle(p)
	}
}

// An HTTP response can be lost while the helper stays up. Invalidate
// even a pending offer timer and show the same terminal-only item a
// restart would restore, without closing the question.
func (s *sess) withdrawDoubtfulAnswerLocked(target string, original *offerReservation) {
	if _, open := s.needs.open[target]; !open {
		return
	}
	if original != nil && s.needs.offers[target] == original {
		if req := s.needs.request[target]; req == original.linked || req == s.needs.asked[target] {
			delete(s.needs.request, target)
		}
		s.withdrawOfferLocked(target, "")
	}
	if it, ok := s.e.log.Get(s.id, target); ok && it.Question != nil {
		it = harness.Clone(it)
		it.Question.RequestID = s.needs.request[target]
		s.publishMappedLocked([]harness.Item{it}, nil)
	}
}

// answeredLocked takes the agent's record that question it was answered,
// with the ask offered for it, if any: settled now, or once the phone's
// answer under way returns.
func (s *sess) answeredLocked(it harness.Item, offer string) {
	p := s.needs.phone[it.ID]
	if p == nil {
		if offer != "" {
			go s.e.closeAs(offer, wire.ResolutionDesk)
		}
		return
	}
	q := *it.Question
	p.record = &q
	// A matching screen or hook can take over after Enter. Never read the
	// current link here. Only our original reservation can gain an ID.
	if current := s.needs.offers[it.ID]; current != nil {
		if offer == "" {
			offer = current.linked // the open event beat OpenAsk's return
		}
		if current == p.reservation {
			p.offer = offer
			current.settling = offer != ""
		} else if offer != "" {
			// The agent recorded an answer. Its newer reminder is obsolete,
			// but nobody answered that reminder.
			go s.e.closeGone(offer, "")
		}
	}
	if p.going {
		return
	}
	delete(s.needs.phone, it.ID)
	go s.e.settle(p)
}

// settle closes the requests of a recorded question by who answered it.
// A request found on screen is closed here only as the phone's: the store
// and the pane watcher close it otherwise.
func (e *Engine) settle(p *phoneAnswer) {
	how := p.verdict()
	if p.offer != "" {
		e.closeAs(p.offer, how)
	}
	if c, ok := e.cfg.Approvals.(phoneCloser); ok && p.linked != "" && p.linked != p.offer && how == wire.ResolutionPhone {
		c.ClosePhone(p.linked)
	}
}

// verdict is who answered: the phone when its answer went out and the
// record shows what it sent, or, when the record says nothing of the
// choice, when its answer was confirmed. An answer still under way (its
// question reset before it returned) counts only if the record shows it.
func (p *phoneAnswer) verdict() string {
	same, known := sameAnswer(*p.record, p.sent)
	switch {
	case known:
		if same && (p.going || p.delivered) {
			return wire.ResolutionPhone
		}
	case p.delivered && !p.doubt && !p.going:
		return wire.ResolutionPhone
	}
	return wire.ResolutionDesk
}

// sameAnswer compares the values sent with the record, question by
// question: known is false when the record says nothing of any choice the
// phone sent. A question it lists with no value says nothing: Codex
// records every question so, and the others do when the agent's reply
// could not be read (dismissed, failed, dropped), which the body does not
// tell apart from a choice left empty on purpose.
func sameAnswer(q harness.QuestionBody, sent map[string][]string) (same, known bool) {
	if q.JoinedAnswer || len(q.AnsweredInWords) > 0 {
		return false, false
	}
	compared := false
	for _, qu := range q.Questions {
		want := nonEmpty(sent[qu.ID])
		got := nonEmpty(q.Answered[qu.ID])
		if len(want) == 0 || len(got) == 0 {
			continue
		}
		if !slices.Equal(answerKeys(qu, want), answerKeys(qu, got)) {
			return false, true
		}
		compared = true
	}
	return compared, compared
}

// answerKeys is values as they compare: option ids where they name one by
// id or label, a number field's values as numbers, the rest as words
// without surrounding space, in a fixed order.
func answerKeys(qu harness.Question, values []string) []string {
	number := strings.HasSuffix(qu.ID, "#") // as the form template marks one
	out := make([]string, 0, len(values))
	for _, v := range values {
		v = strings.TrimSpace(v)
		id := "\x00" + v
		if f, err := strconv.ParseFloat(v, 64); number && err == nil {
			id = "\x00" + strconv.FormatFloat(f, 'g', -1, 64)
		}
		for _, o := range qu.Options {
			if v == o.ID || v == o.Label {
				id = o.ID
				break
			}
		}
		out = append(out, id)
	}
	slices.Sort(out)
	return out
}

// closeAs closes request id with the resolution how, as far as the
// approvals store can.
func (e *Engine) closeAs(id, how string) {
	ask, ok := e.cfg.Approvals.(asker)
	if !ok {
		return
	}
	switch how {
	case wire.ResolutionPhone:
		if c, ok := ask.(phoneCloser); ok {
			c.ClosePhone(id)
			return
		}
	case wire.ResolutionGone:
		e.closeGone(id, "")
		return
	}
	ask.CloseDesk(id)
}

func (e *Engine) closeGone(id, replacedBy string) {
	if c, ok := e.cfg.Approvals.(goneCloser); ok {
		c.CloseGone(id, replacedBy)
		return
	}
	if ask, ok := e.cfg.Approvals.(asker); ok {
		ask.CloseDesk(id)
	}
}

// dropPhoneLocked forgets every answer noted for the session's questions
// (the agent exited, the chat started over) and settles the requests they
// hold: by the record as far as it says, and as withdrawn without one. An
// ask whose only id an answer under way held would otherwise stay pending:
// asks outlive their agent on purpose.
func (s *sess) dropPhoneLocked() {
	for id, p := range s.needs.phone {
		delete(s.needs.phone, id)
		if p.record != nil {
			// A screen request can be the only link. It also needs the
			// recorded verdict when reset beats the answer's return.
			go s.e.settle(p)
		} else if p.offer != "" {
			go s.e.closeGone(p.offer, "")
		}
	}
	s.needs.phone = nil
}
