package dispatch

import (
	"context"
	"crypto/rand"
	"sync"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/approval"
	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/engine"
	"github.com/gettogo/togo/helper/internal/panelock"
	"github.com/gettogo/togo/helper/internal/wire"
	"github.com/gettogo/togo/helper/internal/wire/workspace"
	"github.com/gettogo/togo/helper/internal/workspace/store"
	"github.com/gettogo/togo/helper/internal/workspace/terminal"
)

// fakeAgent stands for the engine: how the adapter answers, the question
// item as it is now, and every answer that reached it.
type fakeAgent struct {
	mu      sync.Mutex
	way     string
	affirms bool
	q       engine.Question
	found   bool
	result  harness.ActionResult
	err     error
	calls   []harness.ActionRequest
	act     func()
}

func (f *fakeAgent) AnswerRoute(context.Context, string) (string, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.way, f.affirms
}

func (f *fakeAgent) QuestionAt(ctx context.Context, session, _ string) (engine.Question, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !panelock.HoldsAnswers(ctx, session) {
		return engine.Question{}, false
	}
	return f.q, f.found
}

func (f *fakeAgent) Act(ctx context.Context, req harness.ActionRequest) (harness.ActionResult, error) {
	if !panelock.HoldsAnswers(ctx, req.Session) {
		panic("an answer went out without the session's answer lock")
	}
	f.mu.Lock()
	f.calls = append(f.calls, req)
	act := f.act
	f.mu.Unlock()
	if act != nil {
		act()
	}
	// No memory of its own: the engine's is tested against the engine
	// (harness/engine/answer_memory_test.go).
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.result, f.err
}

func (f *fakeAgent) sent() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

// fakeApprovals stands for the approval store.
type fakeApprovals struct {
	mu      sync.Mutex
	waiting map[string]wire.Approval
	ended   map[string]approval.Ending
	taken   bool
	err     error
	answers []string
	closed  []string
}

func (f *fakeApprovals) Waiting(id string) (wire.Approval, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	a, ok := f.waiting[id]
	return a, ok
}

func (f *fakeApprovals) Ended(id string) (approval.Ending, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	e, ok := f.ended[id]
	return e, ok
}

func (f *fakeApprovals) AnswerTaken(ctx context.Context, id, raw, by string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.answers = append(f.answers, id+" "+raw)
	if f.err == nil {
		delete(f.waiting, id)
		f.ended[id] = approval.Ending{Resolution: wire.ResolutionPhone}
	}
	return f.taken, f.err
}

func (f *fakeApprovals) AnswerTyped(context.Context, approval.Typed) (approval.TypedEnd, string) {
	panic("typed answers are tested against the approval store itself")
}

func (f *fakeApprovals) ClosePhone(id string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closed = append(f.closed, id)
}

type answerRig struct {
	db      *store.Store
	opts    store.Options
	svc     *Service
	roster  *testRoster
	agent   *fakeAgent
	apr     *fakeApprovals
	request *workspace.Request
}

const answerSession = "s_answerdisp"

// newAnswerRig is a conversation of agent whose question q1 is open, a
// service to answer it, and the agent and approval store it answers
// through. Codex has no prompt writer, so no lane starts.
func newAnswerRig(t *testing.T, mode string) *answerRig {
	t.Helper()
	yes := true
	return newAnswerRigFor(t, mode, []workspace.Choice{{ID: "once", Label: "Once"}, {ID: "deny", Label: "Deny"}, {ID: "text", Label: "Reply", AcceptsText: &yes}})
}

// newAnswerRigFor is newAnswerRig with q1 offering choices.
func newAnswerRigFor(t *testing.T, mode string, choices []workspace.Choice) *answerRig {
	t.Helper()
	ctx := t.Context()
	opts := store.Options{Dir: t.TempDir(), HostID: "h", Now: time.Now, NewID: rand.Text}
	db, err := store.Open(ctx, opts)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	r := &answerRig{db: db, opts: opts, roster: &testRoster{},
		agent: &fakeAgent{way: engine.AnswerByCall, found: true, q: askedWhen(asShown(engine.Question{First: "0", Open: true}), askedAt), result: harness.ActionResult{Result: harness.ResultApplied}},
		apr:   &fakeApprovals{waiting: map[string]wire.Approval{}, ended: map[string]approval.Ending{}}}
	t.Cleanup(func() { r.db.Close() })
	if err := db.RecordReading(ctx, store.Reading{ConversationID: "chat", Conversation: &store.ConversationUpdate{ProjectID: "p", Title: "Test",
		Agent: "codex", Route: "terminal", Generation: "g", Availability: "online", SessionID: answerSession,
		Actions: map[string]store.Offer{"answer": {Available: true}}},
		Runs: []store.RunUpdate{{Native: "u1", Phase: "waiting", StartedAt: time.Now()}},
		Requests: []store.RequestUpdate{{RunNative: "u1", Native: "q1", Question: "Run the tests?", ResponseMode: mode, State: "open",
			Action:  workspace.Action{Kind: "command", Target: "shop", Command: "go test"},
			Choices: choices}},
	}); err != nil {
		t.Fatal(err)
	}
	r.recordAsked(t)
	r.request = r.find(t, "q1")
	r.roster.set(Binding{terminal.Binding{Incarnation: answerProcess, ConversationID: "chat", Generation: "g", SessionID: answerSession, Agent: "codex",
		Availability: "online", OpenRequests: []string{"q1"}, Unanswerable: map[string]string{}}})
	r.svc = Start(ctx, db, nil, r.roster, r.roster)
	r.svc.SetAnswers(r.apr, r.agent)
	t.Cleanup(r.svc.Close)
	return r
}

func (r *answerRig) find(t *testing.T, native string) *workspace.Request {
	t.Helper()
	open, err := r.db.OpenRequests(t.Context(), answerSession)
	if err != nil {
		t.Fatal(err)
	}
	page, err := r.db.Snapshot(t.Context(), store.SnapshotRequest{})
	if err != nil {
		t.Fatal(err)
	}
	for _, o := range open {
		if o.Native != native {
			continue
		}
		for _, it := range page.Items {
			if q, ok := it.(*workspace.Request); ok && q.ID == o.ID {
				return q
			}
		}
	}
	t.Fatalf("request %s not open", native)
	return nil
}

func (r *answerRig) answer(t *testing.T, id, choice string) workspace.Receipt {
	t.Helper()
	q := r.request
	res, err := r.svc.Command(t.Context(), "owner", id, store.Answer{ConversationID: "chat", Generation: "g", RunID: q.RunID,
		RequestID: q.ID, RequestRev: q.Rev, ChoiceID: choice})
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func (r *answerRig) receipt(t *testing.T, id string) workspace.Receipt {
	t.Helper()
	res, err := r.db.ReadReceipt(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func wantState(t *testing.T, got workspace.Receipt, state, reason string) {
	t.Helper()
	if got.State != state || got.Reason != reason {
		t.Fatalf("receipt %s is %s/%s, want %s/%s", got.ID, got.State, got.Reason, state, reason)
	}
}

// Anything other than what is open now is refused before a call is made.
func TestAnAnswerToAnythingButTheOpenRequestSendsNothing(t *testing.T) {
	r := newAnswerRig(t, "live")
	q := *r.request
	for id, in := range map[string]store.Answer{
		"stale":      {ConversationID: "chat", Generation: "g", RunID: q.RunID, RequestID: q.ID, RequestRev: "99", ChoiceID: "once"},
		"run":        {ConversationID: "chat", Generation: "g", RunID: "other", RequestID: q.ID, RequestRev: q.Rev, ChoiceID: "once"},
		"choice":     {ConversationID: "chat", Generation: "g", RunID: q.RunID, RequestID: q.ID, RequestRev: q.Rev, ChoiceID: "always"},
		"generation": {ConversationID: "chat", Generation: "old", RunID: q.RunID, RequestID: q.ID, RequestRev: q.Rev, ChoiceID: "once"},
		"request":    {ConversationID: "chat", Generation: "g", RunID: q.RunID, RequestID: "gone", RequestRev: q.Rev, ChoiceID: "once"},
		"text":       {ConversationID: "chat", Generation: "g", RunID: q.RunID, RequestID: q.ID, RequestRev: q.Rev, ChoiceID: "text"},
	} {
		res, err := r.svc.Command(t.Context(), "owner", id, in)
		if err != nil || res.State != "refused" || res.Reason == "" {
			t.Fatalf("%s: %+v %v", id, res, err)
		}
	}
	// One the binding says cannot be answered from here, or one only keys
	// in the terminal answer.
	r.roster.set(Binding{terminal.Binding{Incarnation: answerProcess, ConversationID: "chat", Generation: "g", SessionID: answerSession, Agent: "codex",
		Availability: "online", OpenRequests: []string{"q1"}, Unanswerable: map[string]string{"q1": "it asks several questions at once"}}})
	wantState(t, r.answer(t, "unanswerable", "once"), "refused", "it asks several questions at once")
	r.roster.set(Binding{terminal.Binding{Incarnation: answerProcess, ConversationID: "chat", Generation: "g", SessionID: answerSession, Agent: "codex",
		Availability: "online", OpenRequests: []string{"q1"}, Unanswerable: map[string]string{}}})
	r.agent.way = engine.AnswerByKeys
	wantState(t, r.answer(t, "typed", "once"), "refused", answerTyped)
	if n := r.agent.sent(); n != 0 {
		t.Fatalf("%d answers reached the agent", n)
	}
}

// A request only the terminal can answer takes no answer.
func TestATerminalOnlyRequestTakesNoAnswer(t *testing.T) {
	r := newAnswerRig(t, "terminal")
	wantState(t, r.answer(t, "k1", "once"), "refused", "terminal_only")
	if n := r.agent.sent(); n != 0 {
		t.Fatalf("%d answers reached the agent", n)
	}
}

// Two clients at once: the first answer goes, the second is refused, and
// only one reaches the agent.
func TestOfTwoAnswersOnlyOneGoes(t *testing.T) {
	r := newAnswerRig(t, "live")
	inside, release := make(chan struct{}), make(chan struct{})
	r.agent.act = func() {
		close(inside)
		<-release
	}
	first := make(chan workspace.Receipt)
	go func() { first <- r.answer(t, "k3", "once") }()
	<-inside
	second := make(chan workspace.Receipt)
	go func() { second <- r.answer(t, "k4", "deny") }()
	time.Sleep(50 * time.Millisecond)
	close(release)
	wantState(t, <-first, "accepted", "")
	if got := <-second; got.State != "refused" || (got.Reason != "already_claimed" && got.Reason != answeredElsewhere) {
		t.Fatalf("second answer %+v", got)
	}
	if n := r.agent.sent(); n != 1 {
		t.Fatalf("%d answers reached the agent", n)
	}
}

// Version 1 or the desk answered first: refused, nothing sent.
func TestAnAnswerAfterVersionOneIsRefused(t *testing.T) {
	r := newAnswerRig(t, "live")
	r.agent.q = engine.Question{First: "0", Answered: true}
	wantState(t, r.answer(t, "k3", "once"), "refused", answeredElsewhere)

	// The Lock Screen answered the question's offered approval: its reply
	// is on its way to the agent.
	r = newAnswerRig(t, "live")
	if err := r.db.RecordReading(t.Context(), store.Reading{ConversationID: "chat", Feed: "items", Identity: "i1", From: 0, To: 1,
		Messages: []store.SourceMessage{{Key: "m-q1", Author: "agent", State: "complete", RequestNative: "q1", RunNative: "u1",
			Item: &harness.Item{ID: "q1", Kind: harness.KindQuestion, At: askedAt, Question: &harness.QuestionBody{RequestID: "ask1",
				Questions: []harness.Question{{ID: "0", Prompt: "Run the tests?"}}}}}}}); err != nil {
		t.Fatal(err)
	}
	r.apr.ended["ask1"] = approval.Ending{Resolution: wire.ResolutionPhone, Decision: "allowed", Choice: "1"}
	wantState(t, r.answer(t, "k3", "once"), "refused", answeredElsewhere)
	if n := r.agent.sent(); n != 0 {
		t.Fatalf("%d answers reached the agent", n)
	}
}

// Version 1 answers between the claim and the call: nothing is sent, and
// the receipt says another answer was first.
func TestVersionOneBetweenClaimAndCall(t *testing.T) {
	r := newAnswerRig(t, "live")
	r.svc.beforeCall = func() {
		r.agent.mu.Lock()
		r.agent.q.Answered = true
		r.agent.mu.Unlock()
	}
	wantState(t, r.answer(t, "k3", "once"), "accepted", "")
	wantState(t, r.receipt(t, "k3"), "refused", answeredElsewhere)
	if n := r.agent.sent(); n != 0 {
		t.Fatalf("%d answers reached the agent", n)
	}
}

// approvalRig holds q1 in the approval store as an ask a hook waits on.
func approvalRig(t *testing.T) *answerRig {
	r := newAnswerRigFor(t, "live", []workspace.Choice{{ID: "1", Label: "Allow"}, {ID: "2", Label: "Deny"}})
	r.apr.waiting["q1"] = wire.Approval{RequestID: "q1", Source: wire.SourceAsk, Title: "Run the tests?",
		Options: []wire.Option{{N: 1, Label: "Allow"}, {N: 2, Label: "Deny"}}}
	r.apr.taken = true
	return r
}

// The hook taking the reply is the acknowledgement: applied.
func TestAHookTakingTheAnswerAppliesIt(t *testing.T) {
	r := approvalRig(t)
	wantState(t, r.answer(t, "k3", "2"), "accepted", "")
	wantState(t, r.receipt(t, "k3"), "applied", "")
	if len(r.apr.answers) != 1 || r.apr.answers[0] != "q1 option:2" {
		t.Fatalf("answers %v", r.apr.answers)
	}
}

// The asker did not take the reply in the time it is given: it may still
// take it, so the answer is uncertain, never "not sent", and it is never
// sent again on its own.
func TestAReplyNotTakenInTimeIsUncertain(t *testing.T) {
	r := approvalRig(t)
	r.apr.taken = false
	r.answer(t, "k3", "1")
	wantState(t, r.receipt(t, "k3"), "uncertain", "delivery_unknown")
	if work, err := r.db.Select(t.Context(), 10); err != nil || len(work) != 0 {
		t.Fatalf("work %+v %v", work, err)
	}
}

// The approval was renewed between the claim and the call: the person saw
// an earlier one, so nothing is sent.
func TestARenewalBetweenClaimAndCallSendsNothing(t *testing.T) {
	r := approvalRig(t)
	r.svc.beforeCall = func() {
		later := time.Now().Add(time.Hour)
		r.apr.mu.Lock()
		a := r.apr.waiting["q1"]
		a.ExpiresAt = &later
		r.apr.waiting["q1"] = a
		r.apr.mu.Unlock()
	}
	r.answer(t, "k3", "1")
	wantState(t, r.receipt(t, "k3"), "withdrawn", requestChanged)
	if len(r.apr.answers) != 0 {
		t.Fatalf("answers %v", r.apr.answers)
	}
}

// An approval answered with keys, of an agent the workspace does not type
// for, is refused with the reason the request gives.
func TestATypedApprovalOfAnotherAgentIsNotAnswered(t *testing.T) {
	r := newAnswerRig(t, "live")
	a := wire.Approval{RequestID: "q1", Source: wire.SourceScreen, Agent: "codex"}
	r.apr.waiting["q1"] = a
	why, _ := terminal.TypedOffer(a)
	wantState(t, r.answer(t, "k3", "once"), "refused", why)
}

// A server that affirms the reply makes the answer applied; one that does
// not leaves it for the agent's record, which settles it.
func TestServerReplies(t *testing.T) {
	r := newAnswerRig(t, "live")
	r.agent.affirms = true
	r.answer(t, "k3", "once")
	wantState(t, r.receipt(t, "k3"), "applied", "")
	if got := r.agent.calls[0]; got.Target != "q1" || string(got.Args["answers"]) != `{"0":["once"]}` {
		t.Fatalf("call %+v", got)
	}

	r = newAnswerRig(t, "live")
	r.answer(t, "k3", "once")
	wantState(t, r.receipt(t, "k3"), "accepted", "")
	if err := r.db.RecordReading(t.Context(), store.Reading{ConversationID: "chat",
		Requests: []store.RequestUpdate{{RunNative: "u1", Native: "q1", State: "answered", Decision: "allowed", ChoiceID: "once"}}}); err != nil {
		t.Fatal(err)
	}
	wantState(t, r.receipt(t, "k3"), "settled", "closed_as_sent")

	r = newAnswerRig(t, "live")
	r.agent.result = harness.ActionResult{Result: harness.ResultFailed, Message: "The answer was not accepted"}
	r.answer(t, "k3", "once")
	wantState(t, r.receipt(t, "k3"), "uncertain", "delivery_unknown")
}

// An answer does not wait behind a prompt holding the pane, nor need the
// prompt writer.
func TestAnAnswerIsNotHeldBehindAPrompt(t *testing.T) {
	r := newAnswerRig(t, "live")
	_, pane, err := panelock.Acquire(t.Context(), answerSession)
	if err != nil {
		t.Fatal(err)
	}
	defer pane()
	r.agent.affirms = true
	r.answer(t, "k3", "once")
	wantState(t, r.receipt(t, "k3"), "applied", "")
}

// Asking again with the same command ID returns its receipt and sends
// nothing more.
func TestARepeatedAnswerIsNotSentTwice(t *testing.T) {
	r := newAnswerRig(t, "live")
	r.agent.affirms = true
	r.answer(t, "k3", "once")
	again := r.answer(t, "k3", "once")
	wantState(t, again, "applied", "")
	if n := r.agent.sent(); n != 1 {
		t.Fatalf("%d answers reached the agent", n)
	}
}

// After a crash between claim and proof the answer is uncertain; it is
// never sent again on its own, and send_again stays refused.
func TestAnAnswerAfterACrashIsLeftToThePerson(t *testing.T) {
	r := newAnswerRig(t, "live")
	r.agent.act = func() { r.db.Close() }
	q := r.request
	// The store goes away while the answer is out: its outcome cannot be
	// written, as when the helper dies there.
	if _, err := r.svc.Command(t.Context(), "owner", "k3", store.Answer{ConversationID: "chat", Generation: "g", RunID: q.RunID,
		RequestID: q.ID, RequestRev: q.Rev, ChoiceID: "once"}); err == nil {
		t.Fatal("the outcome was written to a closed store")
	}
	db, err := store.Open(t.Context(), r.opts)
	if err != nil {
		t.Fatal(err)
	}
	r.db = db
	if _, err := db.Recover(t.Context()); err != nil {
		t.Fatal(err)
	}
	k3 := r.receipt(t, "k3")
	wantState(t, k3, "uncertain", "delivery_unknown")
	q = r.find(t, "q1")
	again, err := db.Accept(t.Context(), "owner", "k5", store.Resolve{ConversationID: "chat", Generation: "g", OriginalCommandID: "k3",
		ReceiptRev: k3.Rev, Decision: "send_again", RunID: q.RunID, RequestID: q.ID, RequestRev: q.Rev, ChoiceID: "once"})
	if err != nil || again.State != "refused" || again.Reason != "unsafe_retry" {
		t.Fatalf("send again %+v %v", again, err)
	}
	arrived, err := db.Accept(t.Context(), "owner", "k6", store.Resolve{ConversationID: "chat", Generation: "g", OriginalCommandID: "k3",
		ReceiptRev: k3.Rev, Decision: "arrived", RunID: q.RunID, RequestID: q.ID, RequestRev: q.Rev, ChoiceID: "once"})
	if err != nil || arrived.State != "applied" {
		t.Fatalf("arrived %+v %v", arrived, err)
	}
	if n := r.agent.sent(); n != 1 {
		t.Fatalf("%d answers reached the agent", n)
	}
}

// The question changes after the claim, keeping its choice ids: the answer
// the person gave to the old one never reaches the new one. The same for
// the question item the agent shows, and for another agent process.
func TestAQuestionChangedAfterTheClaimIsNotAnswered(t *testing.T) {
	for name, change := range map[string]func(r *answerRig){
		"record": func(r *answerRig) {
			if err := r.db.RecordReading(context.Background(), store.Reading{ConversationID: "chat", Requests: []store.RequestUpdate{{
				RunNative: "u1", Native: "q1", Question: "Delete the build folder?", ResponseMode: "live", State: "open",
				Action:  workspace.Action{Kind: "command", Target: "shop", Command: "rm -r build"},
				Choices: []workspace.Choice{{ID: "once", Label: "Once"}, {ID: "deny", Label: "Deny"}}}}}); err != nil {
				panic(err)
			}
		},
		"item": func(r *answerRig) {
			r.agent.mu.Lock()
			r.agent.q.Print = "asked again"
			r.agent.mu.Unlock()
		},
		"process": func(r *answerRig) {
			r.roster.set(Binding{terminal.Binding{ConversationID: "chat", Generation: "g", SessionID: answerSession, Agent: "codex",
				Availability: "online", OpenRequests: []string{"q1"}, Unanswerable: map[string]string{},
				Incarnation: terminal.Incarnation{PID: 42, Started: time.Unix(5, 0)}}})
		},
	} {
		t.Run(name, func(t *testing.T) {
			r := newAnswerRig(t, "live")
			r.svc.beforeCall = func() { change(r) }
			r.answer(t, "k3", "once")
			wantState(t, r.receipt(t, "k3"), "withdrawn", requestChanged)
			if n := r.agent.sent(); n != 0 {
				t.Fatalf("%d answers reached the agent", n)
			}
		})
	}
}

// The answer goes to the question item pinned at admission.
func TestTheCallCarriesThePinnedQuestion(t *testing.T) {
	r := newAnswerRig(t, "live")
	r.agent.q.First = "pinned"
	r.agent.affirms = true
	r.answer(t, "k3", "once")
	if got := string(r.agent.calls[0].Args["answers"]); got != `{"pinned":["once"]}` {
		t.Fatalf("answers %s", got)
	}
}

// An acknowledgement that takes longer than the time given to write it is
// still written: that time starts when the call has ended.
func TestASlowAcknowledgementIsStillRecorded(t *testing.T) {
	r := newAnswerRig(t, "live")
	r.agent.affirms = true
	r.agent.act = func() { time.Sleep(3250 * time.Millisecond) }
	r.answer(t, "k3", "once")
	wantState(t, r.receipt(t, "k3"), "applied", "")
}
