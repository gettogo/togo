package engine

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"slices"
	"time"

	"github.com/gettogo/togo/helper/internal/approval"
	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/wire"
)

// asker opens approvals no pane shows, answered on a channel, as `togo ask`
// does, and closes them when the question is answered elsewhere. The
// approvals store implements it.
type asker interface {
	OpenAsk(ctx context.Context, p wire.AskParams) (wire.Approval, <-chan string)
	CloseDesk(requestID string)
}

// phoneCloser is an asker that can close a request as answered on the
// phone. The approvals store implements it.
type phoneCloser interface {
	ClosePhone(requestID string)
}

// askKeeper is an asker that can keep an ask open while its question is.
// The approvals store implements it.
type askKeeper interface {
	KeepOpen(requestID string, still func() bool)
}

// goneCloser is an asker that can close a request nobody answered, one
// withdrawn. The approvals store implements it.
type goneCloser interface {
	CloseGone(requestID, replacedBy string)
}

// offerGrace is how long an open question waits for the pane watcher to
// find its dialog on screen before the engine offers it as an ask of its
// own. A prompt the watcher finds is the real dialog, answered with keys,
// and the one push comes from it; a question whose dialog the watcher
// cannot read (or an agent answered through its API) gets the engine's.
var offerGrace = 2 * time.Second

// maxAskOptions bounds the choices a notification offers; a longer list
// is answered in the app.
const maxAskOptions = 6

// offerLocked offers an open question as an approval, so the session is
// needs-you wherever the phone looks: the roster's status and its push
// come from pending approvals, and the Lock Screen and the Watch answer
// one. A private reservation links the approval to
// its question (ownerLocked): the app draws the question's card, with
// every option, and not a second one. A permission (Approve and Deny set)
// is offered with those two; one single-choice question with a short list
// is offered with its options, and a label picked from a notification
// answers the question through the adapter; anything else (a batch, a
// multi-select, a text answer, a question under text its form shows,
// which the ask cannot carry, a question the phone cannot answer) is
// offered with no option, which the phone shows as "open Togo". Answered
// anywhere, the offered approval closes.
func (s *sess) offerLocked(it harness.Item) {
	q := it.Question
	if q == nil || len(q.Questions) == 0 {
		return
	}
	n := &s.needs
	req, offered := n.asked[it.ID]
	if len(q.Answered) > 0 {
		// Who answered is settled by what was recorded (phone_answer.go).
		s.answeredLocked(it, req)
		delete(n.asked, it.ID)
		delete(n.offers, it.ID)
		return
	}
	ask, ok := s.e.cfg.Approvals.(asker)
	if !ok {
		return
	}
	if n.asked == nil {
		n.asked = map[string]string{}
		n.offers = map[string]*offerReservation{}
	}
	// Already offered, or already a prompt the watcher found on screen.
	if offered || n.request[it.ID] != "" {
		return
	}
	n.asked[it.ID] = ""
	offer := askOffer(it)
	offer.reservation = &offerReservation{
		token: rand.Text(), occurrence: offer.occurrence, question: offer.question,
		prompt: offer.prompt, options: offer.options,
	}
	// A replay or an expiry can open a fresh notification for a question
	// that is still waiting for the outcome of an earlier answer.
	if p := n.phone[it.ID]; q.Answerable != nil && !*q.Answerable || p != nil && p.doubt {
		offer.reservation.hold.Hold()
	}
	n.offers[it.ID] = offer.reservation
	time.AfterFunc(s.e.scaled(offerGrace), func() { s.e.offerAfterGrace(s, offer, ask) })
}

// withdrawOfferLocked drops a question's offered ask: one not opened yet
// stays closed (offerAfterGrace finds no reservation), one open closes as
// withdrawn. Nobody answered it: a prompt on screen took it over, or the
// question went with its agent or conversation.
func (s *sess) withdrawOfferLocked(id, replacedBy string) {
	req, offered := s.needs.asked[id]
	if !offered {
		return
	}
	if req != "" {
		go s.e.closeGone(req, replacedBy)
	} else if reservation := s.needs.offers[id]; reservation != nil {
		// OpenAsk may have published the ask without returning its id yet.
		// Only that call can read this after the reservation is removed.
		reservation.replacedBy = replacedBy
	}
	delete(s.needs.asked, id)
	delete(s.needs.offers, id)
}

type offerReservation struct {
	hold       approval.OfferHold
	token      string
	linked     string // first request opened for this reservation, under s.mu
	settling   bool   // the answer record already took responsibility for linked, under s.mu
	replacedBy string // under s.mu, only for a matched takeover during OpenAsk
	// The question can change under the same item ID before OpenAsk returns.
	occurrence, question, prompt string
	options                      []string
}

type permissionOffer struct {
	reservation            *offerReservation
	inspection             *wire.Inspection
	occurrence             string
	item, question, prompt string
	options                []string          // labels offered, none for "open Togo"
	approve, deny          string            // labels of a permission's approve and deny
	plain                  bool              // choices, not a yes or no: no option gets a role
	choices                map[string]string // label to option id
}

// askOffer builds the ask for a question item: a permission's two labels,
// a short single-choice list, or nothing to pick.
func askOffer(it harness.Item) permissionOffer {
	q := it.Question
	qu := q.Questions[0]
	prompt := qu.Prompt
	if prompt == "" {
		prompt = qu.Header
	}
	o := permissionOffer{inspection: q.Inspection, occurrence: q.Occurrence, item: it.ID, question: qu.ID, prompt: prompt, choices: map[string]string{}}
	if q.Answerable != nil && !*q.Answerable || len(q.Questions) != 1 || qu.Multi || q.TextAbove {
		return o
	}
	if q.Approve != "" && q.Deny != "" {
		approve, deny := choiceLabel(qu, q.Approve), choiceLabel(qu, q.Deny)
		if approve != "" && deny != "" && approve != deny {
			o.options, o.approve, o.deny = []string{approve, deny}, approve, deny
			o.choices[approve], o.choices[deny] = q.Approve, q.Deny
			return o
		}
	}
	if len(qu.Options) == 0 || len(qu.Options) > maxAskOptions {
		return o
	}
	for _, c := range qu.Options {
		if c.Label == "" {
			return permissionOffer{item: o.item, question: o.question, prompt: o.prompt, inspection: o.inspection, occurrence: o.occurrence, choices: map[string]string{}}
		}
		if _, dup := o.choices[c.Label]; dup {
			return permissionOffer{item: o.item, question: o.question, prompt: o.prompt, inspection: o.inspection, occurrence: o.occurrence, choices: map[string]string{}}
		}
		o.choices[c.Label] = c.ID
		o.options = append(o.options, c.Label)
	}
	// Only a question that really is a yes or a no is offered as one:
	// exactly two options whose words are an approve and a deny. Any other
	// list is choices, with no role, so no surface draws a Yes that would
	// pick one of them.
	if roles := approval.AskRoles(o.options, "", ""); len(o.options) == 2 && slices.Contains(roles, wire.RoleApprove) && slices.Contains(roles, wire.RoleDeny) {
		for i, r := range roles {
			switch r {
			case wire.RoleApprove:
				o.approve = o.options[i]
			case wire.RoleDeny:
				o.deny = o.options[i]
			}
		}
		return o
	}
	o.plain = true
	return o
}

// offerAfterGrace opens the offered ask once the grace passed, unless the
// question was answered, a prompt found on screen took it meanwhile, or
// the ask would offer nothing to pick while a prompt the watcher found is
// already pending: that prompt is the richer request (Goose's confirm list
// beside its record of the question), and an empty one next to it would
// only be answered by mistake.
func (e *Engine) offerAfterGrace(s *sess, o permissionOffer, ask asker) {
	s.mu.Lock()
	if s.needs.offers[o.item] != o.reservation {
		s.mu.Unlock()
		return
	}
	if _, open := s.needs.open[o.item]; !open || s.needs.request[o.item] != "" || s.ctx.Err() != nil || len(o.options) == 0 && s.screenPromptPendingLocked() {
		s.withdrawOfferLocked(o.item, "")
		s.mu.Unlock()
		return
	}
	s.mu.Unlock()
	e.offerPermission(s, o, ask)
}

// screenPromptPendingLocked reports a pending approval the watcher or a
// hook raised for the session: a real prompt, with what it shows.
func (s *sess) screenPromptPendingLocked() bool {
	if s.e.cfg.Approvals == nil {
		return false
	}
	for _, a := range s.e.cfg.Approvals.Pending(s.id) {
		if a.Source != wire.SourceAsk {
			return true
		}
	}
	return false
}

// screenPromptOpenedLocked withdraws the offered asks that have nothing to
// pick: a prompt the watcher found now stands for the session's needs.
func (s *sess) screenPromptOpenedLocked() {
	for id := range s.needs.asked {
		q, open := s.needs.open[id]
		if !open || s.needs.request[id] != "" {
			continue
		}
		if o := askOffer(harness.Item{ID: id, Question: &q}); len(o.options) == 0 {
			s.withdrawOfferLocked(id, "")
		}
	}
}

// reofferOpenLocked offers again every open question that has no offer
// and no prompt on screen: the prompt that stood for it closed.
func (s *sess) reofferOpenLocked() {
	for id := range s.needs.open {
		if _, offered := s.needs.asked[id]; offered || s.needs.request[id] != "" {
			continue
		}
		if it, ok := s.e.log.Get(s.id, id); ok && it.Question != nil {
			s.offerLocked(it)
		}
	}
}

// offerPermission opens the approval, then waits for its answer. An answer
// from the phone answers the question through the adapter; a close any
// other way (answered in the app or at the terminal, expired, the session
// ended) does nothing.
func (e *Engine) offerPermission(s *sess, o permissionOffer, ask asker) {
	ctx := context.Background()
	id := s.id
	a, answers := ask.OpenAsk(o.reservation.hold.Bind(ctx), wire.AskParams{
		OfferID: o.reservation.token, Inspection: o.inspection, SessionID: &id, Title: o.prompt, Options: o.options, Approve: o.approve, Deny: o.deny, Plain: o.plain,
	})
	s.mu.Lock()
	_, open := s.needs.open[o.item]
	still := open && s.needs.offers[o.item] == o.reservation
	replacedBy := o.reservation.replacedBy
	settling := o.reservation.settling && o.reservation.linked == a.RequestID
	if still {
		s.needs.asked[o.item] = a.RequestID
	}
	s.mu.Unlock()
	if still {
		if k, ok := ask.(askKeeper); ok {
			// At its lifetime the ask lasts while the agent's question is
			// open: the agent waits as long as that. The store calls this
			// with none of its locks held, as the engine calls the store
			// with none of its own held.
			k.KeepOpen(a.RequestID, func() bool { return s.offerOpen(o.item, a.RequestID) })
		}
	}
	if !still {
		// A record can beat OpenAsk back from the store. In that case
		// the in-flight answer settles this copy once its result is known.
		if !settling {
			e.closeGone(a.RequestID, replacedBy)
		}
		return
	}
	label, ok := <-answers
	if !ok {
		return
	}
	choice, known := o.choices[label]
	if !known {
		if o.deny == "" {
			return
		}
		choice = o.choices[o.deny]
	}
	raw, err := json.Marshal(map[string][]string{o.question: {choice}})
	if err != nil {
		return
	}
	ctx, valid := s.pinOffer(ctx, o)
	if !valid {
		return
	}
	act := e.act
	if act == nil {
		act = e.Act
	}
	res, err := act(ctx, harness.ActionRequest{
		Session: id, Action: harness.ActionAnswer, Target: o.item, Args: map[string]json.RawMessage{"answers": raw},
	})
	if err != nil || res.Result == harness.ResultFailed {
		e.cfg.Logf("harness: %s: a question answered from the phone was not applied: %v %s", id, err, res.Message)
	}
}

// offerOpen reports whether req is still the ask offered for the open
// question item: not answered, withdrawn, forgotten after the agent
// exited, or left behind by a new conversation or a removed session.
func (s *sess) offerOpen(item, req string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, open := s.needs.open[item]
	return open && s.needs.asked[item] == req && s.ctx.Err() == nil
}

// reofferLocked offers a still-open question again after its offered ask
// expired: the agent still waits, so the session stays needs-you.
func (s *sess) reofferLocked(owner, reqID string) {
	n := &s.needs
	if n.asked[owner] != reqID {
		return
	}
	delete(n.asked, owner)
	delete(n.offers, owner)
	if n.request[owner] == reqID {
		delete(n.request, owner)
	}
	if _, open := n.open[owner]; !open {
		return
	}
	it, ok := s.e.log.Get(s.id, owner)
	if !ok || it.Question == nil {
		return
	}
	body := *it.Question
	body.RequestID = ""
	it.Question = &body
	s.publishMappedLocked([]harness.Item{it}, nil)
}

func (s *sess) offersLocked(id string, a wire.Approval) bool {
	o := s.needs.offers[id]
	return o != nil && o.token == a.OfferID
}

// A late open event for a withdrawn ask belongs to no live question.
func (s *sess) droppedOfferLocked(a wire.Approval) bool {
	if a.OfferID == "" {
		return false
	}
	for _, o := range s.needs.offers {
		if a.OfferID == o.token {
			return false
		}
	}
	return true
}

// choiceLabel is the label of q's option id, or "" when q has none.
func choiceLabel(q harness.Question, id string) string {
	for _, c := range q.Options {
		if c.ID == id {
			return c.Label
		}
	}
	return ""
}
