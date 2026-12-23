package engine

import (
	"cmp"
	"context"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/spec"
	"github.com/gettogo/togo/helper/internal/panelock"
	"github.com/gettogo/togo/helper/internal/wire"
)

// How an adapter's answer action reaches the agent.
const (
	// AnswerByHook: a waiting hook takes the reply (Claude Code's
	// AskUserQuestion), and keys only when no hook waits.
	AnswerByHook = "hook"
	// AnswerByCall: a call to the agent's own server (OpenCode, Codex).
	AnswerByCall = "call"
	// AnswerByKeys: keys typed into the agent's dialog.
	AnswerByKeys = "keys"
)

type noKeysKey struct{}

// noKeys is why an answer that would have to be typed was not.
const noKeys = "This answer would have to be typed into the terminal"

// WithoutKeys returns a context under which an answer is given only by a
// hook or a call, never typed: the caller has not checked the screen the
// way a typed answer needs.
func WithoutKeys(ctx context.Context) context.Context {
	return context.WithValue(ctx, noKeysKey{}, true)
}

func withoutKeys(ctx context.Context) bool {
	v, _ := ctx.Value(noKeysKey{}).(bool)
	return v
}

// AnswerRoute says how the session's adapter answers, or "" when it has no
// answer action. affirms is set when the agent's server answers the call
// for this very reply: OpenCode 2's reply endpoints do, recorded on 2.2.5.
// Codex takes a reply to its server request without a word back.
func (e *Engine) AnswerRoute(ctx context.Context, session string) (way string, affirms bool) {
	s, err := e.served(ctx, session)
	if err != nil || s.ad == nil {
		return "", false
	}
	act, ok := s.ad.Actions[harness.ActionAnswer]
	if !ok {
		return "", false
	}
	routes := []spec.Routes{act.Routes}
	if len(act.Branch) > 0 {
		routes = routes[:0]
		for _, b := range act.Branch {
			routes = append(routes, b.Routes)
		}
	}
	for _, r := range routes {
		w := AnswerByKeys
		switch {
		case r.Builtin == "claude_ask":
			w = AnswerByHook
		case r.Builtin == "rpc_reply", r.HTTP != nil, r.RPC != nil:
			w = AnswerByCall
		}
		if way != "" && way != w {
			// Branches that answer in different ways: the strictest counts.
			return AnswerByKeys, false
		}
		way = w
	}
	return way, way == AnswerByCall && s.ad.Adapter.Adapter == "opencode2"
}

// Question is an open question item as an answer sees it.
type Question struct {
	Inspection *wire.Inspection
	Occurrence string
	// Fields and the live reply route belong to this same read.
	Fields      []harness.Question
	FormAdapter string
	// First is the id of its first question, the one a single answer
	// answers.
	First string
	// Open is false once the item is gone or the agent recorded an
	// answer; Answered is set when an answer was recorded, or this
	// process already sent one to the question as it is now.
	Open, Answered bool
	// InDoubt holds a retry without claiming the question was answered.
	InDoubt bool
	// Print identifies what the item asks, and when it was asked: an
	// answer pinned to one print is never sent to another.
	Print string
	// OfferLink is the phone request opened by the reservation in Print.
	// A screen or hook taking its place cannot set this.
	OfferLink string
	// Prompt, Options and AllowText are what its first question asks, as
	// the workspace shows it to a person: the prompt, else the header,
	// else "Question".
	Prompt    string
	Options   []harness.Choice
	AllowText bool
	// Count is how many questions the item asks, Multi whether its first
	// takes several choices, and Answerable whether the adapter takes an
	// answer to it from here.
	Count      int
	Multi      bool
	Answerable bool
	// At is when the agent asked it: the same question asked again under
	// the same id, as Codex's request numbers start over in a new process,
	// is asked at another time.
	At time.Time
}

// QuestionAt reads the question item target of session. The caller holds
// the session's answer lock, so what it reads stays true until it answers.
func (e *Engine) QuestionAt(ctx context.Context, session, target string) (Question, bool) {
	s, err := e.served(ctx, session)
	if err != nil {
		return Question{}, false
	}
	if !panelock.HoldsAnswers(ctx, session) {
		return Question{}, false
	}
	// One read of the item: everything said of it comes from this copy, so
	// a question asked anew meanwhile is never half of what is returned.
	s.mu.Lock()
	it, ok := e.log.Get(s.id, target)
	it = harness.Clone(it)
	endpoint := s.env.Endpoint
	var adapter, print, linked string
	if ok {
		print, linked = s.answerPinLocked(it)
		adapter = s.formAdapterLocked(it)
	}
	s.mu.Unlock()
	if !ok || it.Question == nil || len(it.Question.Questions) == 0 {
		return Question{}, false
	}
	adapter = e.liveFormAdapter(session, endpoint, adapter, it)
	if afterQuestionRead != nil {
		afterQuestionRead()
	}
	first := it.Question.Questions[0]
	q := Question{Inspection: it.Question.Inspection, Fields: it.Question.Questions, FormAdapter: adapter, First: first.ID, Occurrence: it.Question.Occurrence, Open: len(it.Question.Answered) == 0, Print: print, OfferLink: linked,
		Prompt: cmp.Or(first.Prompt, first.Header, "Question"), Options: first.Options, AllowText: first.AllowText,
		Count: len(it.Question.Questions), Multi: first.Multi, Answerable: it.Question.Answerable == nil || *it.Question.Answerable,
		At: it.At}
	if q.Open && e.questionInDoubt(session, questionIdentity(it)) {
		q.InDoubt = true
	} else if !q.Open || e.answeredHereAs(s, target, print) {
		q.Answered = true
	}
	return q, true
}

// afterQuestionRead runs, in tests, right after QuestionAt read the item:
// a question asked anew there must not change what it returns.
var afterQuestionRead func()

type pinnedKey struct{}

// WithQuestion returns a context under which an answer goes only to the
// question item whose print is print: the one the person's answer was
// pinned to. One asked anew since is refused as changed.
func WithQuestion(ctx context.Context, print string) context.Context {
	return context.WithValue(ctx, pinnedKey{}, print)
}

// pinnedTo is the print an answer is pinned to, "" when none.
func pinnedTo(ctx context.Context) string {
	p, _ := ctx.Value(pinnedKey{}).(string)
	return p
}
