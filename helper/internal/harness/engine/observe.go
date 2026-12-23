package engine

import (
	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/wire"
)

// Observer is told what the engine published to a session's chat, after
// redaction and limits, in the order the chat got it. It runs with the
// session's lock held, so it must copy what it keeps, never block and never
// call back into the engine. It only watches: nothing it does reaches the
// agent or the chat.
type Observer interface {
	Published(Published)
}

// Published is one batch the engine published to a session's chat.
type Published struct {
	Session string
	// Run is the start of the session (session.Session.Run) the batch was
	// read under; 0 when it is not known.
	Run int
	// Adapter and Version name the adapter serving the session and the
	// agent version its gate saw ("" when unknown).
	Adapter, Version string
	// Conversation is the agent's own id for the conversation the chat
	// shows: the one the mappers name (harness.StateConversation), else the
	// agent's session id, else empty. Named tells the two apart: true only
	// when a mapper named the conversation itself. Claude Code's
	// SessionStart can name it before the transcript exists.
	Conversation string
	Named        bool
	// Title is the agent's own title for the conversation, where its
	// adapter reads one into the mappers' state: OMP's title records
	// ("title"), Pi's session name ("session_title"). Empty when it has none.
	Title string
	// TitleGone: the agent took back the title it gave the conversation, so
	// Title is empty because there is none now, not because none is known.
	TitleGone bool
	// Generation counts the times the chat started over in this engine,
	// which it does for a new conversation in the same terminal.
	Generation uint64
	// Mapped is true when the items came from the agent's own records
	// through the adapter's mappers. The engine's own notes (a prompt the
	// phone sent before the agent recorded it, notices about the helper)
	// are not: their ids are the engine's and do not survive a restart.
	Mapped bool
	// Notice is true for the engine's note that the agent shows a dialog
	// only the terminal can answer: a person waits on it as on a request.
	Notice bool
	// Approvals is true when the items are the approval store's own: each
	// an approval with a request id that does not change, which belongs in
	// the record as much as the agent's records do.
	Approvals bool
	// Restoring is true while a feed's past is read again: when the
	// session starts, after a helper restart, and when the agent's file was
	// cut or replaced.
	Restoring bool
	Items     []harness.Item
	// Native maps the id the engine gave a prompt from the phone to the
	// agent's own id for it, once the agent recorded it: the item is then
	// published under the phone's id, and only the agent's id is the same
	// after a restart.
	Native map[string]string
	// Status is the status block this batch set, merged as the chat shows
	// it; nil when the batch did not change it.
	Status *harness.StatusBlock
	// History says how far the conversation's history is read when the
	// batch was published (HistoryLoading, HistoryComplete or
	// HistoryUnavailable with HistoryReason). A batch may carry only this.
	History, HistoryReason string
}

type observerBox struct{ o Observer }

// SetObserver makes o see every batch published from now on; nil stops it.
// Sessions already running are not replayed to it, so it is set before
// the engine serves any.
func (e *Engine) SetObserver(o Observer) {
	if o == nil {
		e.observer.Store(nil)
		return
	}
	e.observer.Store(&observerBox{o})
}

// observeLocked hands a published batch to the observer, if there is one.
func (s *sess) observeLocked(items []harness.Item, status *harness.StatusBlock, mapped, approvals, notice bool) {
	box := s.e.observer.Load()
	if box == nil || s.ad == nil || (len(items) == 0 && status == nil) {
		return
	}
	st, _ := s.mapperStateLocked()
	conv, named := s.conversationLocked(st)
	var native map[string]string
	for agentID, phoneID := range s.phoneAlias {
		if native == nil {
			native = map[string]string{}
		}
		native[phoneID] = agentID
	}
	history, why := s.historyLocked()
	s.histSaid = history + "\x00" + why
	title := ConversationTitle(st)
	gone := titleGone(st, conv)
	if conv != "" && (title != "" || gone) {
		s.titleSaid = titleKey(conv, title, gone)
	}
	s.tellLocked(box.o, Published{
		Conversation: conv, Named: named, Title: title, TitleGone: gone, Mapped: mapped, Approvals: approvals, Notice: notice,
		Items: items, Native: native, Status: status, History: history, HistoryReason: why})
}

// publishMappedLocked publishes what the mappers made of the agent's own
// records, so an observer can tell them from the engine's own notes. That
// includes the engine restating those items under the agent's ids: the
// turn and tools an exit or a failure ends, what an idle mapper closes.
func (s *sess) publishMappedLocked(items []harness.Item, ops []harness.Op) {
	s.fromAgent = true
	s.publishLocked(items, ops)
	s.fromAgent = false
}

// Waiting is what a session waits on a person for, as the engine and the
// approval store know it now, read for one conversation of the chat.
type Waiting struct {
	Session string
	// Conversation, Named and Generation are as in Published: the set
	// belongs to that conversation and that start of the chat only.
	Conversation string
	Named        bool
	Generation   uint64
	Requests     []WaitingRequest
	// Linked names pending approvals a question item stands for: the
	// same prompt, recorded once, as the question.
	Linked []string
	// MissingQuestions means a source could not be read. Items are live
	// but an absent question cannot be declared closed.
	MissingQuestions bool
}

// WaitingRequest is one open question or approval. Item is the chat's
// item for it, Approval what the approval store holds (approvals only).
type WaitingRequest struct {
	ID       string
	Item     harness.Item
	Approval *wire.Approval
	// FormAdapter names a live hook or server route, or omp's key driver,
	// which answers one choice of one question.
	FormAdapter string
}

// Waiting reads what the session waits on now. ok is false when it cannot
// be told: the session is not served, or its adapter is still starting.
// That is not the same as nothing open, and must not be taken for it.
// An approval its question item stands for is left out: they are one
// prompt. An approval the chat has no item for is given one, as the chat
// would draw it, so nothing pending is left out.
func (e *Engine) Waiting(session string) (Waiting, bool) {
	e.mu.Lock()
	s, ok := e.sessions[session]
	e.mu.Unlock()
	if !ok || s.ad == nil {
		return Waiting{}, false
	}
	select {
	case <-s.ready:
	default:
		return Waiting{}, false
	}
	s.mu.Lock()
	// A first read of OpenCode's pending lists can outlast the workspace
	// close grace. An empty set during that read is not a cancellation.
	if s.ctx.Err() != nil || s.openCode2() && (s.held != nil || s.histGate.waiting != nil || s.histGate.early) {
		s.mu.Unlock()
		return Waiting{}, false
	}
	endpoint := s.env.Endpoint
	w := s.waitingLocked()
	s.mu.Unlock()
	for i := range w.Requests {
		r := &w.Requests[i]
		r.FormAdapter = e.liveFormAdapter(s.id, endpoint, r.FormAdapter, r.Item)
	}
	return w, true
}

func (s *sess) waitingLocked() Waiting {
	e := s.e
	st, _ := s.mapperStateLocked()
	w := Waiting{Session: s.id, Conversation: st[StateConversation], Named: true, Generation: s.convGen}
	w.MissingQuestions = s.histGate.pending != nil
	if w.Conversation == "" {
		w.Conversation = st["harness_session"]
		w.Named = s.claudePathLocked(w.Conversation) != ""
	}
	for id, q := range s.needs.open {
		it, ok := s.e.log.Get(s.id, id)
		var formAdapter string
		if !ok || it.Question == nil {
			// Its item fell out of the chat's bounded log, but the agent
			// still waits on it: it is given an item from what the engine
			// keeps of it, so the set stays complete.
			q := q
			it = harness.Item{ID: id, Kind: harness.KindQuestion, Question: &q}
		} else {
			formAdapter = s.formAdapterLocked(it)
		}
		w.Requests = append(w.Requests, WaitingRequest{ID: id, Item: it, FormAdapter: formAdapter})
	}
	if e.cfg.Approvals != nil {
		// An approval is the same prompt as a question item when the
		// engine offered the question as it, linked them, or is about to.
		linked := map[string]bool{}
		for _, id := range s.needs.request {
			linked[id] = true
		}
		for _, id := range s.needs.asked {
			linked[id] = true
		}
		for _, id := range s.needs.relink {
			linked[id] = true
		}
		for _, a := range e.cfg.Approvals.Pending(s.id) {
			it, ok := s.e.log.Get(s.id, "approval-"+a.RequestID)
			// An offer of a question still opening has no id yet in the
			// engine's links, but is the question's all the same.
			offer := a.OfferID != ""
			if linked[a.RequestID] || offer || (ok && it.Approval != nil && it.Approval.Owner != "") {
				w.Linked = append(w.Linked, a.RequestID)
				continue
			}
			if !ok {
				it = harness.Item{ID: "approval-" + a.RequestID, TurnID: s.turn, Kind: harness.KindApproval, At: a.CreatedAt,
					Approval: &harness.ApprovalBody{RequestID: a.RequestID}}
			}
			a := a
			w.Requests = append(w.Requests, WaitingRequest{ID: a.RequestID, Item: it, Approval: &a})
		}
	}
	// The items share what they point to with the chat's log, which the
	// engine goes on changing once the lock is let go: the caller gets
	// its own copy.
	w.Requests = harness.Clone(w.Requests)
	return w
}

// publishApprovalsLocked publishes the approval store's own items: not the
// agent's records, but each is a request with an id of its own.
func (s *sess) publishApprovalsLocked(items []harness.Item, ops []harness.Op) {
	s.fromApprovals = true
	s.publishLocked(items, ops)
	s.fromApprovals = false
}

// publishNoticeLocked publishes the engine's note that a dialog only the
// terminal can answer is up.
func (s *sess) publishNoticeLocked(items []harness.Item) {
	s.fromNotice = true
	s.publishLocked(items, nil)
	s.fromNotice = false
}

// ConversationTitle is the agent's own title for the conversation in the
// mappers' state: OMP's title records ("title"), Pi's session name
// ("session_title"); "" when the agent gave none.
func ConversationTitle(state map[string]string) string {
	if t := state["title"]; t != "" {
		return t
	}
	return state["session_title"]
}

// conversationLocked is the conversation the chat shows, from the mappers'
// state, and whether a mapper named it itself (Published).
func (s *sess) conversationLocked(st map[string]string) (string, bool) {
	if conv := st[StateConversation]; conv != "" {
		return conv, true
	}
	conv := st["harness_session"]
	return conv, s.claudePathLocked(conv) != ""
}

// titleChangedLocked tells the observer the agent's own title for the
// conversation, or that the agent took it back, when that changed since it
// was last told: a record that names the conversation (OMP's
// title_change, Pi's session_info) may come with nothing to show, and may
// be the last one for a while.
func (s *sess) titleChangedLocked() {
	box := s.e.observer.Load()
	if box == nil || s.ad == nil {
		return
	}
	st, _ := s.mapperStateLocked()
	title := ConversationTitle(st)
	conv, named := s.conversationLocked(st)
	gone := titleGone(st, conv)
	if !s.titleNewsLocked(conv, title, gone) {
		return
	}
	s.tellLocked(box.o, Published{Conversation: conv, Named: named, Title: title, TitleGone: gone})
}

// tellLocked hands the observer a batch, with what every batch carries:
// the session, the start it was read under, the adapter and version that
// read it and where the chat stands. All batches go through here, so none
// can be taken for another start's.
func (s *sess) tellLocked(o Observer, p Published) {
	p.Session, p.Run, p.Version = s.id, s.info.Run, s.version
	p.Generation, p.Restoring = s.convGen, s.restoring
	if s.ad != nil {
		p.Adapter = s.ad.Adapter.Adapter
	}
	o.Published(p)
}

// titleNewsLocked reports whether the observer was not told the title, or
// its removal (gone), for conv yet, and notes that it is now. The
// conversation counts: another one with the same title has not been told
// it. A state that knows no title is no news, and nothing is told before
// the conversation is named; a title read before then goes with the
// conversation's first batch.
func (s *sess) titleNewsLocked(conv, title string, gone bool) bool {
	if conv == "" || (title == "" && !gone) || titleKey(conv, title, gone) == s.titleSaid {
		return false
	}
	s.titleSaid = titleKey(conv, title, gone)
	return true
}

// titleKey is what the observer is told of a conversation's title.
func titleKey(conv, title string, gone bool) string {
	if gone {
		return conv + "\x01"
	}
	return conv + "\x00" + title
}

// titleGone reports whether the agent took back its title for conv
// (harness.StateTitleGone names it). Only that says so: a state with no
// title knows none, as a fresh mapper that has not read the title again
// does, which removes nothing.
func titleGone(state map[string]string, conv string) bool {
	return conv != "" && state[harness.StateTitleGone] == conv && ConversationTitle(state) == ""
}
