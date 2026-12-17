package dispatch

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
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
// can be tied to the request the person saw (approval/typed.go). A typed
// answer is pinned and looked at last like any other; its keys then check
// the screen once more before each one.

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
	answerUntied      = "The question waiting cannot be told apart from another one. Answer it in the terminal."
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

// target is a request as the agent and the approval store name it, and
// what the person saw of it, pinned when the answer is admitted: the
// answer goes to that and nothing else.
type target struct {
	session, generation, native, linked, expires string
	conversation, agent                          string
	// approval is set for a request the approval store holds itself;
	// typed for one of those answered with keys in its dialog.
	approval, typed bool
	affirms         bool
	// asked is the request as the store held it; incarnation the agent
	// process; seen the approval as the store holds it; first and print
	// the question item: its first question and what it asks.
	asked       store.OpenRequest
	incarnation terminal.Incarnation
	seen        wire.Approval
	first       string
	print       string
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
	if why := pin(locked, &t, apr, eng); why != "" {
		return refuse(ctx, why)
	}
	r, w, err := s.db.Admit(locked, principal, id, in, gate)
	if err != nil || w.EffectID == "" {
		return r, err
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
			err = s.record(ctx, w.EffectID, store.AnswerNotSent, res.Reason)
		}
		return r, err
	}
	if s.beforeCall != nil {
		s.beforeCall()
	}
	// The last look, after the claim and right before the reply goes.
	if why := s.unchanged(locked, t, w.EffectID, apr, eng); why != "" {
		outcome := store.AnswerNotSent
		if why == answeredElsewhere {
			outcome = store.AnswerElsewhere
		}
		return r, s.record(ctx, w.EffectID, outcome, why)
	}
	outcome, why := send(locked, t, w, apr, eng)
	if (outcome == store.AnswerAcknowledged || outcome == store.AnswerSent) && t.linked != "" {
		// The Lock Screen's copy of the question: answered from here, so
		// a late answer there learns that it lost.
		apr.ClosePhone(t.linked)
	}
	return r, s.record(ctx, w.EffectID, outcome, why)
}

// record writes what came of an answer. Its time starts here, not before
// the call: an acknowledgement that took long must still be written, even
// when the client that sent the command has gone.
func (s *Service) record(ctx context.Context, effect string, outcome store.AnswerOutcome, why string) error {
	finish, done := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer done()
	return s.db.RecordAnswer(finish, effect, outcome, why)
}

// target finds what the request is in the agent and the approval store,
// and why it cannot be answered from here, if it cannot.
func (s *Service) target(ctx context.Context, in store.Answer, apr Approvals, eng Answerer) (target, string) {
	b, err := s.bindAnswer(ctx, in.ConversationID)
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
	case o.Generation != b.Generation:
		// The agent process the request was recorded under is not the
		// one the conversation is bound to now: its generation names it.
		return target{}, requestChanged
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
	t := target{session: b.SessionID, generation: b.Generation, native: o.Native, linked: o.Linked, expires: o.ExpiresAt,
		conversation: in.ConversationID, agent: b.Agent, asked: *o, incarnation: b.Incarnation}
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
		t.typed = true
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

// bindAnswer binds the conversation. Right after a helper restart one is
// only read back from the store until its session shows it again: an
// answer then waits for it as Stop does (waitForBinding), instead of
// being refused while the agent waits on it. What it may answer is checked
// afterwards, on its own.
func (s *Service) bindAnswer(ctx context.Context, id string) (Binding, error) {
	return s.waitForBinding(ctx, id, func(ctx context.Context) (Binding, error) {
		probe, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		return s.bind.Bind(probe, id)
	})
}

// stillOpen looks, under the session's answer lock, at what the agent and
// the approval store say of the request now: nobody else may answer it
// while the lock is held, so an open request stays open until this answer.
func stillOpen(ctx context.Context, t target, apr Approvals, eng Answerer) string {
	why, _, _ := observe(ctx, t, apr, eng)
	return why
}

// observe is one look at the request: why it cannot be answered now, if it
// cannot, and the question item or approval as that same look saw it.
func observe(ctx context.Context, t target, apr Approvals, eng Answerer) (string, engine.Question, wire.Approval) {
	if t.approval {
		a, ok := apr.Waiting(t.native)
		switch {
		case !ok:
			return ended(apr, t.native), engine.Question{}, a
		case expiresAt(a) != t.expires:
			// Renewed since the person saw it.
			return requestChanged, engine.Question{}, a
		}
		return "", engine.Question{}, a
	}
	if t.linked != "" {
		if _, ok := apr.Waiting(t.linked); !ok {
			if why := ended(apr, t.linked); why == answeredElsewhere {
				return why, engine.Question{}, wire.Approval{}
			}
		}
	}
	q, ok := eng.QuestionAt(ctx, t.session, t.native)
	switch {
	case !ok:
		// Not found is not closed: the session may not be served yet, or its
		// chat is being read again. The record says when it is closed.
		return answerNotReady, q, wire.Approval{}
	case q.InDoubt:
		return approval.TypedInDoubt, q, wire.Approval{}
	case q.Answered:
		return answeredElsewhere, q, wire.Approval{}
	case !q.Open:
		return requestClosed, q, wire.Approval{}
	}
	return "", q, wire.Approval{}
}

// pin looks at the request under the answer lock and keeps what it is
// now, which the last look compares.
func pin(ctx context.Context, t *target, apr Approvals, eng Answerer) string {
	why, q, a := observe(ctx, *t, apr, eng)
	if why != "" {
		return why
	}
	// The one look under the lock is what the answer is for, and only if
	// it is what the person was shown: never a second read.
	if t.approval {
		// A typed answer is held to both: what the person was shown, and
		// the whole request as the approval asks it, command and expiry.
		if !shownApproval(a, t.asked) || (t.typed && !terminal.SameApproval(t.asked, a)) {
			return requestChanged
		}
		t.seen = a
		return ""
	}
	if !shownQuestion(q, t.asked) || !askedThen(q, t.asked) {
		return requestChanged
	}
	t.first, t.print = q.First, q.Print
	return ""
}

// shownQuestion reports whether question item q asks what request asked
// showed the person: its prompt, and its choices with their labels.
func shownQuestion(q engine.Question, asked store.OpenRequest) bool {
	var want []workspace.Choice
	for _, o := range q.Options {
		want = append(want, workspace.Choice{ID: o.ID, Label: cmp.Or(o.Label, o.ID)})
	}
	// The whole form: one answer is for a form of one question with one
	// choice to take, which is all the request shows. A form that gained a
	// question, or now takes several choices, is another form.
	return q.Count == 1 && !q.Multi && q.Answerable && q.Prompt == asked.Question &&
		sameChoices(want, q.AllowText || len(q.Options) == 0, asked.Choices)
}

// askedThen reports whether question item q was asked when the request
// the person saw was: the same question asked again under the same id,
// before the store has caught up, is another ask. Without a time recorded
// it cannot be told, and nothing is sent.
func askedThen(q engine.Question, asked store.OpenRequest) bool {
	at, err := time.Parse(time.RFC3339Nano, asked.AskedAt)
	return (asked.Occurrence == "" || q.Occurrence == asked.Occurrence) && err == nil && !q.At.IsZero() && q.At.Equal(at)
}

// shownApproval is shownQuestion for an approval the approval store holds.
func shownApproval(a wire.Approval, asked store.OpenRequest) bool {
	question := a.Title
	if a.Detail != nil && *a.Detail != "" {
		question += "\n" + *a.Detail
	}
	if a.Change != "" {
		// A file's change, as its request shows it (terminal.askedBy).
		question = a.Title + "\n\n" + a.Change
	}
	var want []workspace.Choice
	for _, o := range a.Options {
		want = append(want, workspace.Choice{ID: strconv.Itoa(o.N), Label: o.Label})
	}
	return cmp.Or(question, "Approval") == asked.Question && sameChoices(want, a.AllowText, asked.Choices)
}

// sameChoices compares offered choices, and whether a typed reply is one,
// with the request's.
func sameChoices(want []workspace.Choice, text bool, asked []workspace.Choice) bool {
	var got []workspace.Choice
	typed := false
	for _, c := range asked {
		if c.AcceptsText != nil && *c.AcceptsText {
			typed = true
			continue
		}
		got = append(got, workspace.Choice{ID: c.ID, Label: c.Label})
	}
	return typed == text && slices.Equal(want, got)
}

// unchanged is the last look before the answer goes: the claim still
// stands, the agent process, the request in the store, the approval and the
// question item are what was pinned. Anything else is another question,
// which this answer never reaches.
func (s *Service) unchanged(ctx context.Context, t target, effect string, apr Approvals, eng Answerer) string {
	if held, err := s.db.AnswerHeld(ctx, effect); err != nil || !held {
		return requestChanged
	}
	probe, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	b, err := s.bind.Bind(probe, t.conversation)
	if err != nil || b.SessionID != t.session || b.Generation != t.generation || b.Incarnation != t.incarnation ||
		b.Availability != "online" || !slices.Contains(b.OpenRequests, t.native) || b.Unanswerable[t.native] != "" {
		return requestChanged
	}
	open, err := s.db.OpenRequests(ctx, t.session)
	if err != nil {
		return requestChanged
	}
	i := slices.IndexFunc(open, func(o store.OpenRequest) bool { return o.ID == t.asked.ID })
	if i < 0 || !sameRequest(open[i], t.asked) {
		return requestChanged
	}
	// Last, one look at the request itself, right before the call: open,
	// unanswered and the very one pinned, all from the same read.
	why, q, a := observe(ctx, t, apr, eng)
	switch {
	case why != "":
		return why
	case t.approval && !reflect.DeepEqual(a, t.seen):
		return requestChanged
	case !t.approval && (q.Print != t.print || q.First != t.first):
		return requestChanged
	}
	return ""
}

// sameRequest compares what a person sees of a request: its question,
// target, choices and their labels, deadline and how it is answered.
func sameRequest(a, b store.OpenRequest) bool {
	return a.Occurrence == b.Occurrence && a.Native == b.Native && a.RunNative == b.RunNative && a.Generation == b.Generation && a.Question == b.Question &&
		a.ResponseMode == b.ResponseMode && a.ExpiresAt == b.ExpiresAt && a.Linked == b.Linked &&
		reflect.DeepEqual(a.Action, b.Action) && reflect.DeepEqual(a.Choices, b.Choices)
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
			// The asker did not take the reply in time; it is left for it
			// and may still be taken, so it cannot be told whether it went.
			return store.AnswerAmbiguous, ""
		}
		return failed(err)
	}
	answers, err := json.Marshal(map[string][]string{t.first: {w.ChoiceID}})
	if err != nil {
		return store.AnswerNotSent, ""
	}
	res, err := eng.Act(engine.WithQuestion(engine.WithoutKeys(ctx), t.print), harness.ActionRequest{Session: t.session, Action: harness.ActionAnswer,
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
	case harness.ReasonUntied:
		return store.AnswerNotSent, answerUntied
	case harness.ReasonChanged:
		return store.AnswerNotSent, requestChanged
	}
	// A server that refused, or a call that timed out: it cannot be told.
	return store.AnswerAmbiguous, ""
}

// typedWait bounds a typed answer from its claim: the pane lease, the
// look, the keys and the wait for the dialog to go.
const typedWait = 15 * time.Second

// sendTyped types the chosen option into the approval's dialog, which
// must still be the one pinned (seen) and draw what the person was shown
// before each key. Once its claim is committed it is not cut short by the
// caller going away: keys stopped halfway leave a menu moved and nothing
// confirmed.
func sendTyped(ctx context.Context, t target, w store.Work, apr Approvals) (store.AnswerOutcome, string) {
	n, err := strconv.Atoi(w.ChoiceID)
	if err != nil {
		return store.AnswerNotSent, requestChanged
	}
	typing, cancel := context.WithTimeout(context.WithoutCancel(ctx), typedWait)
	defer cancel()
	end, why := apr.AnswerTyped(typing, approval.Typed{RequestID: t.native, N: n, Asks: asksAsSeen(t),
		Shows: func(p detect.Prompt, screen string) bool {
			return terminal.ShowsAsked(t.agent, t.asked, p, screen)
		}})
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

// asksAsSeen is what an approval must be at each key of a typed answer:
// the whole approval the look before it pinned, every field of it, and
// the request the person saw. A field is never left out of it by name.
func asksAsSeen(t target) func(wire.Approval) bool {
	return func(a wire.Approval) bool { return reflect.DeepEqual(a, t.seen) && terminal.SameApproval(t.asked, a) }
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
