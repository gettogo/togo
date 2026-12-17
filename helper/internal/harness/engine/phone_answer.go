package engine

import (
	"encoding/json"
	"slices"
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
	// record is the agent's record of the question once answered; offer
	// and linked the requests it settles: the ask the engine offered and
	// the request found on screen.
	record        *harness.QuestionBody
	offer, linked string
}

// sentAnswers reads the answers an answer action carries.
func sentAnswers(raw json.RawMessage) map[string][]string {
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return nil
	}
	return answerArgs(map[string]any{"answers": v})
}

// phoneBegins notes an answer about to go to question target.
func (s *sess) phoneBegins(target string, sent map[string][]string) *phoneAnswer {
	p := &phoneAnswer{sent: sent, going: true}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.needs.phone == nil {
		s.needs.phone = map[string]*phoneAnswer{}
	}
	s.needs.phone[target] = p
	return p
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
		s.mu.Unlock()
		return
	}
	delete(s.needs.phone, target)
	s.mu.Unlock()
	if p.record != nil {
		s.e.settle(p)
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
	p.record, p.linked = &q, s.needs.request[it.ID]
	if offer != "" {
		p.offer = offer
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
	if c, ok := e.cfg.Approvals.(phoneCloser); ok && p.linked != "" && how == wire.ResolutionPhone {
		c.ClosePhone(p.linked)
	}
}

// verdict is who answered: the phone when its answer went out and the
// record shows what it sent, or, when the record cannot be compared, when
// its answer was confirmed.
func (p *phoneAnswer) verdict() string {
	if !p.delivered {
		return wire.ResolutionDesk
	}
	same, known := sameAnswer(*p.record, p.sent)
	if same || !known && !p.doubt {
		return wire.ResolutionPhone
	}
	return wire.ResolutionDesk
}

// sameAnswer compares the values sent with the record, question by
// question, as option ids: known is false when the record cannot say
// (it lost the words, or lacks a question the phone answered).
func sameAnswer(q harness.QuestionBody, sent map[string][]string) (same, known bool) {
	if q.JoinedAnswer || len(q.AnsweredInWords) > 0 {
		return false, false
	}
	compared := false
	for _, qu := range q.Questions {
		want := nonEmpty(sent[qu.ID])
		if len(want) == 0 {
			continue
		}
		got, ok := q.Answered[qu.ID]
		if !ok {
			return false, false
		}
		if !slices.Equal(choiceIDs(qu, want), choiceIDs(qu, got)) {
			return false, true
		}
		compared = true
	}
	return compared, compared
}

// choiceIDs is values as option ids where they name one by id or label,
// the rest as typed words, in a fixed order.
func choiceIDs(qu harness.Question, values []string) []string {
	out := make([]string, 0, len(values))
	for _, v := range values {
		v = strings.TrimSpace(v)
		id := "\x00" + v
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
		if c, ok := ask.(goneCloser); ok {
			c.CloseGone(id)
			return
		}
	}
	ask.CloseDesk(id)
}
