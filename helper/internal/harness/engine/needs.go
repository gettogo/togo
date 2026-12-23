package engine

import (
	"slices"
	"strings"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/wire"
)

// needsState links question items to the approval that is the same prompt
// at the terminal, so the chat draws one card, and remembers whether a
// hook-fed chat was told it needs its hooks installed.
type needsState struct {
	open    map[string]harness.QuestionBody // unanswered question items by id
	request map[string]string               // question item id to its request id
	relink  []string                        // approval items to republish with their owner
	asked   map[string]string               // permission question id to the approval offering it ("" while it opens)
	// offers identifies a reservation before the ask has a request id.
	// Titles and choices can be identical for unrelated commands.
	offers map[string]*offerReservation
	// phone holds, by question item, an answer sent to it whose question
	// the agent has not recorded answered yet (phone_answer.go). Set when
	// an answer begins; gone when it returns without having gone out, when
	// the record settles it, when the agent exits and when the chat
	// starts over.
	phone map[string]*phoneAnswer
	hint  bool // the setup-hooks notice is showing
}

// needsOpenLocked reports whether a question item is unanswered or an
// approval of the session is pending.
func (s *sess) needsOpenLocked() bool {
	if len(s.needs.open) > 0 {
		return true
	}
	return s.e.cfg.Approvals != nil && len(s.e.cfg.Approvals.Pending(s.id)) > 0
}

// questionLocked decorates a question item before it is stored: whether
// the phone can answer it, and the request it is linked to. It returns
// the Needs row ops the item implies: an open question is a row of the
// session's Needs section, whatever the adapter emits itself (a row of
// the same id merges), and an answered one takes its row away. This is
// the shared needs-you contract: the mission summary, the roster and the
// watcher's "done" all read it, and offerLocked gives it a push.
func (s *sess) questionLocked(it *harness.Item) []harness.Op {
	n := &s.needs
	if n.open == nil {
		n.open, n.request = map[string]harness.QuestionBody{}, map[string]string{}
	}
	s.inspectPermissionLocked(it)
	// Restore a marked question as terminal-only. During the call the
	// mark protects against a crash, but a refresh must not change the
	// question's own pin. Live key replies keep their offer for settlement.
	p := n.phone[it.ID]
	inDoubt := len(it.Question.Answered) == 0 &&
		(p == nil && s.e.questionInDoubt(s.id, questionIdentity(*it)) ||
			p != nil && !p.going && p.doubt && s.openCode2())
	if _, ok := s.ad.Actions[harness.ActionAnswer]; !ok || inDoubt {
		// On a copy: the body is shared with whoever published the item
		// (a mapper may keep it), which must not see the engine's mark.
		f := false
		q := *it.Question
		q.Answerable = &f
		it.Question = &q
	}
	s.atTerminalLocked(it)
	var ops []harness.Op
	if len(it.Question.Answered) > 0 {
		if store, ok := s.e.cfg.Approvals.(questionKeeper); ok && !it.Question.ReplyDisconnected {
			store.QuestionClosed(s.id, questionIdentity(*it))
		}
		delete(n.open, it.ID)
		if p != nil {
			s.detachReplacementLocked(it, p)
		}
		ops = []harness.Op{{Op: harness.OpRemove, Section: harness.SectionNeeds, ID: it.ID}}
	} else {
		n.open[it.ID] = *it.Question
		if row := s.questionRow(*it); row != nil {
			ops = []harness.Op{{Op: harness.OpUpsert, Section: harness.SectionNeeds, Row: row}}
		}
	}
	if req := n.request[it.ID]; req != "" {
		it.Question.RequestID = req
		return ops
	}
	if len(it.Question.Answered) > 0 || s.e.cfg.Approvals == nil {
		return ops
	}
	for _, a := range s.e.cfg.Approvals.Pending(s.id) {
		if s.formAsks(a) {
			// Its dialog was read before the server named it. Offered
			// anew, each time it is asked has a request of its own.
			if s.drawnLocked(*it.Question, a.Form) {
				go s.e.closeGone(a.RequestID, "")
			}
			continue
		}
		if s.offersLocked(it.ID, a) || sameQuestion(*it.Question, a) {
			s.linkQuestionLocked(it.ID, a)
			it.Question.RequestID = a.RequestID
			n.relink = append(n.relink, a.RequestID)
			return ops
		}
	}
	return ops
}

// Once the agent records the answer, an external request that took the
// original link must stand on its own. Leaving its owner set hides it
// both from the phone's Needs list and from the workspace.
func (s *sess) detachReplacementLocked(it *harness.Item, p *phoneAnswer) {
	req := s.needs.request[it.ID]
	if req == "" || req == p.linked || s.e.cfg.Approvals == nil {
		return
	}
	for _, a := range s.e.cfg.Approvals.Pending(s.id) {
		if a.RequestID == req && a.OfferID == "" {
			delete(s.needs.request, it.ID)
			it.Question.RequestID = p.linked
			s.publishApprovalLocked(a, "")
			return
		}
	}
}

// questionRow is the Needs row of an open question item: its first
// prompt, how many questions follow, and the way to answer it (the answer
// action, or the terminal when the phone cannot).
func (s *sess) questionRow(it harness.Item) *harness.Row {
	q := it.Question
	if q == nil || len(q.Questions) == 0 {
		return nil
	}
	first := q.Questions[0]
	title := first.Prompt
	if title == "" {
		title = first.Header
	}
	if title == "" {
		title = s.ad.Name + " is asking"
	}
	row := harness.Row{ID: it.ID, Title: clipRunes(s.e.red.String(title), harness.MaxTitle), State: harness.StateWaiting}
	if !it.At.IsZero() {
		at := it.At
		row.Started = &at
	}
	switch {
	case len(q.Questions) > 1:
		row.Subtitle = itoa(int64(len(q.Questions))) + " questions"
	case first.Header != "":
		row.Subtitle = clipRunes(s.e.red.String(first.Header), harness.MaxTitle)
	}
	if q.Answerable == nil || *q.Answerable {
		row.Actions = []harness.ActionRef{{ID: harness.ActionAnswer, Label: "Answer", Role: harness.RolePrimary}}
	} else {
		row.Open = &harness.Open{Kind: harness.OpenTerminal, Ref: s.id}
	}
	return &row
}

// Remember only the first link from the reserved offer itself. A matching
// title or a screen prompt taking its place cannot inherit the answer pin.
func (s *sess) linkQuestionLocked(id string, a wire.Approval) {
	if o := s.needs.offers[id]; o != nil && o.linked == "" && o.token == a.OfferID {
		o.linked = a.RequestID
	}
	s.needs.request[id] = a.RequestID
}

// ownerLocked names the open question item a new approval is, and links
// the question to it. A prompt the watcher found on screen takes over
// from an ask the engine offered for the same question: the screen one is
// the real dialog, answerable with keys, and two pending requests would
// mean two pushes.
func (s *sess) ownerLocked(a wire.Approval) string {
	n := &s.needs
	replacement := s.replacementOwnerLocked(a)
	for id, q := range n.open {
		if replacement != "" && id != replacement {
			continue
		}
		offered := s.offersLocked(id, a)
		if !offered && !sameQuestion(q, a) {
			continue
		}
		if !offered {
			// Preserve ordinary withdrawals when the legacy chat link is
			// too weak to name a successor on the phone.
			var next string
			if id == replacement {
				next = a.RequestID
			}
			s.withdrawOfferLocked(id, next)
		}
		if n.request[id] == a.RequestID {
			return id
		}
		s.linkQuestionLocked(id, a)
		if it, ok := s.e.log.Get(s.id, id); ok && it.Question != nil {
			body := *it.Question
			body.RequestID = a.RequestID
			it.Question = &body
			s.publishMappedLocked([]harness.Item{it}, nil)
		}
		return id
	}
	return ""
}

// The watcher reads a terminal. It sees neither the agent's item ID nor
// the token that ties our ask to that item. A title, a snippet containing
// earlier output, or a shared Yes/No menu alone cannot establish a
// replacement. Require one open question with that exact prompt, its
// choices in order and the same live reservation that offered them.
func (s *sess) replacementOwnerLocked(a wire.Approval) string {
	if a.SessionID == nil || *a.SessionID != s.id || a.OfferID != "" || a.SignIn != nil ||
		(a.Source != wire.SourceScreen && a.Source != wire.SourceHook) {
		return ""
	}
	var owner string
	for id, q := range s.needs.open {
		if !dialogMatchesQuestion(q, a) {
			continue
		}
		if owner != "" {
			return ""
		}
		owner = id
	}
	r := s.needs.offers[owner]
	if owner == "" || r == nil {
		return ""
	}
	q := s.needs.open[owner]
	current := askOffer(harness.Item{ID: owner, Question: &q})
	if r.occurrence != current.occurrence || r.question != current.question ||
		r.prompt != current.prompt || !slices.Equal(r.options, current.options) {
		return ""
	}
	return owner
}

func dialogMatchesQuestion(q harness.QuestionBody, a wire.Approval) bool {
	if len(q.Questions) != 1 || a.Title == "" || q.Questions[0].Prompt != a.Title {
		return false
	}
	if q.Inspection != nil || a.Inspection != nil || a.Subject != nil {
		x, y := q.Inspection, a.Inspection
		if x == nil || y == nil || !x.CompleteSource() || !y.CompleteSource() ||
			x.Redacted || y.Redacted || x.OmittedBytes != 0 || y.OmittedBytes != 0 ||
			x.Text == "" || x.Kind != y.Kind || x.Text != y.Text {
			return false
		}
	}
	choices := q.Questions[0].Options
	if len(choices) < 2 || len(a.Options) != len(choices) {
		return false
	}
	seen := make(map[string]bool, len(choices))
	for i, c := range choices {
		if c.Label == "" || seen[c.Label] || c.Label != a.Options[i].Label {
			return false
		}
		seen[c.Label] = true
	}
	return true
}

// relinkLocked republishes approval items whose question arrived after
// them, now carrying their owner.
func (s *sess) relinkLocked() {
	n := &s.needs
	if len(n.relink) == 0 {
		return
	}
	reqs := n.relink
	n.relink = nil
	owners := map[string]string{}
	for id, req := range n.request {
		owners[req] = id
	}
	var items []harness.Item
	for _, req := range reqs {
		it, ok := s.e.log.Get(s.id, "approval-"+req)
		if !ok || it.Approval == nil || it.Approval.Owner != "" {
			continue
		}
		body := *it.Approval
		body.Owner = owners[req]
		it.Approval = &body
		items = append(items, it)
	}
	if len(items) > 0 {
		s.publishApprovalsLocked(items, nil)
	}
}

// sameQuestion reports whether request a is one of q's questions at the
// terminal: it shows the question's prompt, or offers all its options.
func sameQuestion(q harness.QuestionBody, a wire.Approval) bool {
	if a.OfferID != "" {
		return false
	}
	for _, qu := range q.Questions {
		if qu.Prompt != "" && (a.Title == qu.Prompt || strings.Contains(a.Snippet, qu.Prompt)) {
			return true
		}
		if len(qu.Options) > 0 && len(a.Options) > 0 && offersAll(a, qu.Options) {
			return true
		}
	}
	return false
}

// hookHintAfter is how long a chat fed only by hooks waits for its first
// hook before it says the hooks are missing.
var hookHintAfter = 20 * time.Second

// hookHintID is the notice the app links to its integration setup.
const hookHintID = "setup-hooks"

// watchHookFeeds shows the setup-hooks notice when the chat's only feeds
// are agent hooks and none has fired a while after the session started.
func (s *sess) watchHookFeeds() {
	if !s.hookOnlyChat() {
		return
	}
	time.AfterFunc(hookHintAfter, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.ctx.Err() != nil || s.hookFiredLocked() || s.needs.hint {
			return
		}
		s.needs.hint = true
		s.publishLocked([]harness.Item{s.hookNotice("warning",
			"The chat needs "+s.ad.Name+"'s hooks, which never fired. Set them up from Togo, or run togo hooks install.")}, nil)
	})
}

// hookFiredLocked clears the notice once a hook arrived.
func (s *sess) hookFiredLocked() bool {
	for _, name := range s.ad.feedOrder {
		if s.ad.Feeds[name].Hook != nil && s.last[name] != nil {
			if s.needs.hint {
				s.needs.hint = false
				s.publishLocked([]harness.Item{s.hookNotice("info", "Hooks connected.")}, nil)
			}
			return true
		}
	}
	return false
}

func (s *sess) hookNotice(level, text string) harness.Item {
	return harness.Item{ID: hookHintID, Kind: harness.KindNotice, At: s.e.cfg.Now(),
		Notice: &harness.NoticeBody{Level: level, Code: harness.NoticeFallback, Text: text}}
}

// hookOnlyChat reports whether the adapter shows a chat whose every feed
// is an agent hook.
func (s *sess) hookOnlyChat() bool {
	if !harness.Has(s.ad.Capabilities, harness.CapChat) || len(s.ad.feedOrder) == 0 {
		return false
	}
	for _, name := range s.ad.feedOrder {
		if f := s.ad.Feeds[name]; f.Hook == nil && f.Statusline == nil {
			return false
		}
	}
	return true
}

// unansweredLocked returns the session's open question items as they read
// once the agent that asked is gone: nothing can answer them from the
// phone any more. Their offers to the Lock Screen are withdrawn.
func (s *sess) unansweredLocked() []harness.Item {
	var out []harness.Item
	for id := range s.needs.open {
		s.withdrawOfferLocked(id, "")
		it, ok := s.e.log.Get(s.id, id)
		if !ok || it.Question == nil {
			continue
		}
		body, no := *it.Question, false
		body.Answerable, body.RequestID = &no, ""
		it.Question, it.Seq = &body, 0
		out = append(out, it)
	}
	return out
}

// forgetQuestionsLocked stops counting the questions of an agent that
// exited as needing the user and takes their Needs rows away. Left open,
// they kept the session at "needs you" and held back every later done.
func (s *sess) forgetQuestionsLocked() {
	s.dropPhoneLocked()
	if len(s.needs.open) == 0 {
		return
	}
	var ops []harness.Op
	for id := range s.needs.open {
		ops = append(ops, harness.Op{Op: harness.OpRemove, Section: harness.SectionNeeds, ID: id})
		delete(s.needs.request, id)
	}
	s.needs.open = nil
	s.publishLocked(nil, ops)
}
