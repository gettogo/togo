package dispatch

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"time"

	"github.com/gettogo/togo/helper/internal/api"
	"github.com/gettogo/togo/helper/internal/approval"
	"github.com/gettogo/togo/helper/internal/detect"
	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/engine"
	"github.com/gettogo/togo/helper/internal/panelock"
	"github.com/gettogo/togo/helper/internal/session"
	"github.com/gettogo/togo/helper/internal/wire"
	"github.com/gettogo/togo/helper/internal/wire/workspace"
	"github.com/gettogo/togo/helper/internal/workspace/store"
	"github.com/gettogo/togo/helper/internal/workspace/terminal"
)

// An answer goes the way version 1 sends it, through the same functions
// and under the same answer lock per session, so the two cannot both
// answer one request. It needs no prompt writer and never waits behind a
// prompt. It goes to a hook that waits for the reply, a call to the
// agent's own server, or as keys into a dialog on the agent's screen that
// can be tied to the request the person saw (approval/typed.go).

// Reasons an answer is refused before anything is sent.
const (
	answeredElsewhere = "answered_elsewhere"
	requestClosed     = "request_closed"
	requestChanged    = "request_changed"
	answerNotReady    = "The agent cannot be reached from here now."
	answerBusy        = "Another answer to this agent is being sent. Nothing was sent; try again."
	answerTyped       = "It is answered with keys in the terminal, which the workspace does not type yet."
	answerText        = "A typed reply is not sent from the workspace yet. Answer it in the terminal."
	answerTerminal    = "It can only be answered in the terminal."
	answerUnserved    = "This agent cannot answer from here."
)

// answerFeed marks an answer's claim. Its proof is the hook taking it or
// the server affirming it, or the agent's record closing the request.
const answerFeed = "answer"

// Answerer is the engine as an answer uses it.
type Answerer interface {
	AnswerRoute(ctx context.Context, session string) (way string, affirms bool)
	QuestionAt(ctx context.Context, session, target string) (engine.Question, bool)
	Act(ctx context.Context, req harness.ActionRequest) (harness.ActionResult, error)
}

// Approvals is the approval store as an answer uses it.
type Approvals interface {
	Waiting(requestID string) (wire.Approval, bool)
	Ended(requestID string) (approval.Ending, bool)
	AnswerTaken(ctx context.Context, requestID, raw, by string) (bool, error)
	AnswerTyped(ctx context.Context, t approval.Typed) (approval.TypedEnd, string)
	ClosePhone(requestID string)
}

// answerServed names the agents whose answers the workspace sends: a hook
// takes Claude Code's, the agent's own server OpenCode's and Codex's.
func answerServed(agent, adapter string) bool {
	switch agent {
	case "claude", "codex":
		return adapter == agent
	case "opencode", "opencode2":
		return adapter == "opencode" || adapter == "opencode2"
	}
	return false
}

// SetAnswers gives the service the approval store, and an engine other
// than its own, to answer through.
func (s *Service) SetAnswers(a Approvals, e Answerer) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.approvals = a
	if e != nil {
		s.answerer = e
	}
}

func (s *Service) answerWays() (Approvals, Answerer) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.approvals, s.answerer
}

// target is a request as the agent and the approval store name it.
type target struct {
	session, generation, native, linked, expires, agent string
	// approval is set for a request the approval store holds itself;
	// typed for one of those answered with keys in its dialog, which must
	// still ask what asked records, the revision the person saw.
	approval, typed bool
	affirms         bool
	asked           store.OpenRequest
}

func (s *Service) answer(ctx context.Context, principal, id string, in store.Answer) (workspace.Receipt, error) {
	// A command seen before gets its receipt and nothing more.
	if _, err := s.db.ReadReceipt(ctx, id); !errors.Is(err, store.ErrNotFound) {
		if err != nil {
			return workspace.Receipt{}, err
		}
		return s.db.Accept(ctx, principal, id, in)
	}
	gate := store.Admission{ConversationID: in.ConversationID, Generation: in.Generation}
	refuse := func(ctx context.Context, why string) (workspace.Receipt, error) {
		gate.Refuse = why
		r, _, err := s.db.Admit(ctx, principal, id, in, gate)
		return r, err
	}
	apr, eng := s.answerWays()
	t, why := s.target(ctx, in, apr, eng)
	if why != "" {
		return refuse(ctx, why)
	}
	wait, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	locked, release, err := panelock.AcquireAnswers(wait, t.session)
	if err != nil {
		return refuse(ctx, answerBusy)
	}
	defer release()
	if why := stillOpen(locked, t, apr, eng); why != "" {
		return refuse(ctx, why)
	}
	r, w, err := s.db.Admit(locked, principal, id, in, gate)
	if err != nil || w.EffectID == "" {
		return r, err
	}
	// Recording an outcome gets its own time, counted from when it
	// starts: typing an answer can take seconds before it.
	record := func(outcome store.AnswerOutcome, why string) error {
		finish, done := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer done()
		return s.db.RecordAnswer(finish, w.EffectID, outcome, why)
	}
	res, err := s.db.Claim(locked, store.ClaimRequest{EffectID: w.EffectID, Correlation: id,
		Mark: store.Mark{Feed: answerFeed, Identity: t.generation}})
	if err != nil {
		// The claim may have committed: nothing is sent, and a restart
		// finds it uncertain.
		return r, err
	}
	if !res.Claimed {
		if !res.Withdrawn {
			err = record(store.AnswerNotSent, res.Reason)
		}
		return r, err
	}
	if s.beforeCall != nil {
		s.beforeCall()
	}
	// The last look, after the claim and right before the reply goes.
	if why := stillOpen(locked, t, apr, eng); why != "" {
		outcome := store.AnswerNotSent
		if why == answeredElsewhere {
			outcome = store.AnswerElsewhere
		}
		return r, record(outcome, why)
	}
	outcome, why := send(locked, t, w, apr, eng)
	if (outcome == store.AnswerAcknowledged || outcome == store.AnswerSent) && t.linked != "" {
		// The Lock Screen's copy of the question: answered from here, so
		// a late answer there learns that it lost.
		apr.ClosePhone(t.linked)
	}
	return r, record(outcome, why)
}

// target finds what the request is in the agent and the approval store,
// and why it cannot be answered from here, if it cannot.
func (s *Service) target(ctx context.Context, in store.Answer, apr Approvals, eng Answerer) (target, string) {
	probe, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	b, err := s.bind.Bind(probe, in.ConversationID)
	if err != nil || b.ConversationID != in.ConversationID || b.SessionID == "" || b.Generation != in.Generation ||
		b.Availability != "online" || apr == nil || eng == nil {
		return target{}, answerNotReady
	}
	open, err := s.db.OpenRequests(ctx, b.SessionID)
	if err != nil {
		return target{}, answerNotReady
	}
	var o *store.OpenRequest
	for i := range open {
		if open[i].ID == in.RequestID && open[i].ConversationID == in.ConversationID {
			o = &open[i]
		}
	}
	switch {
	case o == nil:
		return target{}, requestClosed
	case o.ResponseMode == "terminal":
		return target{}, "terminal_only"
	case b.Unanswerable[o.Native] != "":
		return target{}, b.Unanswerable[o.Native]
	}
	for _, c := range o.Choices {
		if c.ID == in.ChoiceID && c.AcceptsText != nil && *c.AcceptsText {
			return target{}, answerText
		}
	}
	t := target{session: b.SessionID, generation: b.Generation, native: o.Native, linked: o.Linked, expires: o.ExpiresAt, agent: b.Agent}
	if a, ok := apr.Waiting(o.Native); ok {
		t.approval = true
		if a.Source == wire.SourceAsk {
			return t, ""
		}
		if why, _ := terminal.TypedOffer(a); why != "" {
			return target{}, why
		}
		if strconv.FormatInt(o.Rev, 10) != in.RequestRev || !terminal.SameApproval(*o, a) {
			// What the agent asks now is not what the person saw.
			return target{}, requestChanged
		}
		t.typed, t.asked = true, *o
		return t, ""
	}
	if _, ok := apr.Ended(o.Native); ok {
		t.approval = true
		return t, ""
	}
	way, affirms := eng.AnswerRoute(ctx, b.SessionID)
	switch way {
	case engine.AnswerByHook, engine.AnswerByCall:
	case engine.AnswerByKeys:
		return target{}, answerTyped
	default:
		return target{}, answerUnserved
	}
	t.affirms = affirms
	return t, ""
}

// stillOpen looks, under the session's answer lock, at what the agent and
// the approval store say of the request now: nobody else may answer it
// while the lock is held, so an open request stays open until this answer.
func stillOpen(ctx context.Context, t target, apr Approvals, eng Answerer) string {
	if t.approval {
		if a, ok := apr.Waiting(t.native); ok {
			if expiresAt(a) != t.expires || (t.typed && !terminal.SameApproval(t.asked, a)) {
				// Renewed or changed since the person saw it.
				return requestChanged
			}
			return ""
		}
		return ended(apr, t.native)
	}
	if t.linked != "" {
		if _, ok := apr.Waiting(t.linked); !ok {
			if why := ended(apr, t.linked); why == answeredElsewhere {
				return why
			}
		}
	}
	q, ok := eng.QuestionAt(ctx, t.session, t.native)
	switch {
	case !ok:
		return requestClosed
	case q.Answered:
		return answeredElsewhere
	case !q.Open:
		return requestClosed
	}
	return ""
}

func ended(apr Approvals, id string) string {
	if e, ok := apr.Ended(id); ok && (e.Resolution == wire.ResolutionPhone || e.Resolution == wire.ResolutionDesk) {
		return answeredElsewhere
	}
	return requestClosed
}

func expiresAt(a wire.Approval) string {
	if a.ExpiresAt == nil {
		return ""
	}
	return a.ExpiresAt.UTC().Format(time.RFC3339Nano)
}

// send gives the answer the way version 1 does and says what came of it.
func send(ctx context.Context, t target, w store.Work, apr Approvals, eng Answerer) (store.AnswerOutcome, string) {
	if t.typed {
		return sendTyped(ctx, t, w, apr)
	}
	if t.approval {
		taken, err := apr.AnswerTaken(ctx, t.native, "option:"+w.ChoiceID, wire.ByPhone)
		switch {
		case err == nil && taken:
			return store.AnswerAcknowledged, ""
		case err == nil:
			// The asker gave up as the reply came: nothing reached it.
			return store.AnswerNotSent, ""
		}
		return failed(err)
	}
	answers, err := json.Marshal(map[string][]string{firstQuestion(ctx, t, eng): {w.ChoiceID}})
	if err != nil {
		return store.AnswerNotSent, ""
	}
	res, err := eng.Act(engine.WithoutKeys(ctx), harness.ActionRequest{Session: t.session, Action: harness.ActionAnswer,
		Target: t.native, Args: map[string]json.RawMessage{"answers": answers}})
	if err != nil {
		return failed(err)
	}
	switch res.Result {
	case harness.ResultApplied:
		if res.Acknowledged || t.affirms {
			return store.AnswerAcknowledged, ""
		}
		return store.AnswerSent, ""
	case harness.ResultFallback:
		return store.AnswerNotSent, ""
	}
	switch res.Reason {
	case harness.ReasonAnswered:
		return store.AnswerElsewhere, ""
	case harness.ReasonClosed:
		return store.AnswerNotSent, requestClosed
	}
	// A server that refused, or a call that timed out: it cannot be told.
	return store.AnswerAmbiguous, ""
}

// typedWait bounds a typed answer from its claim: the pane lease, the
// look, the keys and the wait for the dialog to go.
const typedWait = 15 * time.Second

// sendTyped types the chosen option into the approval's dialog. Once its
// claim is committed it is not cut short by the caller going away: keys
// stopped halfway leave a menu moved and nothing confirmed.
func sendTyped(ctx context.Context, t target, w store.Work, apr Approvals) (store.AnswerOutcome, string) {
	n, err := strconv.Atoi(w.ChoiceID)
	if err != nil {
		return store.AnswerNotSent, requestChanged
	}
	typing, cancel := context.WithTimeout(context.WithoutCancel(ctx), typedWait)
	defer cancel()
	end, why := apr.AnswerTyped(typing, approval.Typed{RequestID: t.native, N: n,
		Asks:  func(a wire.Approval) bool { return terminal.SameApproval(t.asked, a) },
		Shows: func(p detect.Prompt, screen string) bool { return terminal.ShowsAsked(t.agent, t.asked, p, screen) }})
	switch {
	case end == approval.TypedTaken:
		// The dialog left the screen after our keys. That proves nothing
		// about who answered it: the record settles it.
		return store.AnswerSent, ""
	case end == approval.TypedDoubt:
		return store.AnswerAmbiguous, ""
	case why == approval.TypedElsewhere:
		return store.AnswerElsewhere, ""
	}
	return store.AnswerNotSent, why
}

func firstQuestion(ctx context.Context, t target, eng Answerer) string {
	q, _ := eng.QuestionAt(ctx, t.session, t.native)
	return q.First
}

// failed reads an error from a version 1 answer path: refusals that sent
// nothing, or a failure that may have sent something.
func failed(err error) (store.AnswerOutcome, string) {
	var conflict *api.CodeError
	var params *session.InvalidParamsError
	switch {
	case errors.Is(err, panelock.ErrBusy):
		return store.AnswerNotSent, "busy"
	case errors.As(err, &params), errors.Is(err, approval.ErrUnknown):
		return store.AnswerNotSent, ""
	case errors.As(err, &conflict):
		if c, ok := conflict.Data.(approval.Conflict); ok && c.Reason == wire.ConflictAnswered {
			return store.AnswerElsewhere, ""
		}
		return store.AnswerNotSent, requestClosed
	}
	return store.AnswerAmbiguous, ""
}
