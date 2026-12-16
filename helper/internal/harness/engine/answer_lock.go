package engine

import (
	"context"
	"encoding/json"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/panelock"
)

// Every answer to a session goes out under the session's answer lock
// (panelock.AcquireAnswers), the same lock the approvals store takes for
// the Lock Screen and the Watch, and the workspace for its answers. Under
// it the request is checked once more: an answer this process already sent
// to the same question is not sent a second time while the agent has not
// yet recorded the first. A hook reply or a server call has no screen to
// look at, so without this two devices could both answer.
//
// That memory lasts only until the agent's record catches up. It ends
// when the record shows the question closed or gone, when the question is
// asked anew, when the chat starts over, the agent is restarted or exits,
// or its endpoint is replaced, and after answerMemory in any case.

// answerMemory is how long an answer sent from here keeps a second one
// back while the agent records nothing. It is hookHintAfter, the time
// version 1 already gives an agent's records to arrive before it says
// they are missing; after it a person may answer again.
var answerMemory = hookHintAfter

// sentAnswer is an answer this process sent to a question item.
type sentAnswer struct {
	print string
	at    time.Time
	era   answerEra
}

// answerEra is what must stay the same for a sent answer to still stand
// for the question: the chat, the agent's run in its pane and endpoint.
type answerEra struct {
	conv       uint64
	relaunched time.Time
	exits      uint64
	endpoint   string
}

func (e *Engine) answerEra(s *sess) answerEra {
	e.eps.mu.Lock()
	ep := e.eps.byID[s.id]
	e.eps.mu.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	return answerEra{conv: s.convGen, relaunched: s.relaunchedAt, exits: s.exits.Load(), endpoint: ep.generation}
}

type answeringKey struct{}

// insideAnswer reports that ctx is an answer's own call into Act, past the
// lock and the memory.
func insideAnswer(ctx context.Context) bool {
	v, _ := ctx.Value(answeringKey{}).(bool)
	return v
}

// answerLocked checks and keeps the memory of sent answers for every
// answer, whoever holds the session's answer lock: one the workspace
// already holds is not taken twice.
func (e *Engine) answerLocked(ctx context.Context, s *sess, req harness.ActionRequest) (harness.ActionResult, error) {
	ctx, release, err := panelock.AcquireAnswers(ctx, s.id)
	if err != nil {
		return harness.ActionResult{}, err
	}
	defer release()
	ctx = context.WithValue(ctx, answeringKey{}, true)
	// What Act refuses before anything else, it still refuses first.
	if _, ok := s.ad.Actions[req.Action]; !ok {
		return e.Act(ctx, req)
	}
	if _, err := checkArgs(req.Args); err != nil {
		return harness.ActionResult{}, err
	}
	if e.answeredHere(s, req.Target) {
		return harness.ActionResult{Result: harness.ResultFailed, Message: "The question was already answered",
			Reason: harness.ReasonAnswered}, nil
	}
	res, err := e.Act(ctx, req)
	if err == nil && res.Result == harness.ResultApplied {
		era := e.answerEra(s)
		print := e.questionPrint(s, req.Target)
		s.mu.Lock()
		if s.answered == nil {
			s.answered = map[string]sentAnswer{}
		}
		s.answered[req.Target] = sentAnswer{print: print, at: e.cfg.Now(), era: era}
		s.mu.Unlock()
	}
	return res, err
}

// answeredHere reports whether an answer from this process still stands
// for the question target as it is now, and forgets one that no longer
// does.
func (e *Engine) answeredHere(s *sess, target string) bool {
	era := e.answerEra(s)
	print := e.questionPrint(s, target)
	s.mu.Lock()
	defer s.mu.Unlock()
	a, ok := s.answered[target]
	if !ok {
		return false
	}
	if print == "" || a.print != print || a.era != era || e.cfg.Now().Sub(a.at) >= answerMemory {
		delete(s.answered, target)
		return false
	}
	return true
}

// answeredSeenLocked forgets the answer sent to an item the record shows
// closed, or no longer a question. Called for every item published.
func (s *sess) answeredSeenLocked(it harness.Item) {
	if _, ok := s.answered[it.ID]; !ok {
		return
	}
	if it.Question == nil || len(it.Question.Answered) > 0 {
		delete(s.answered, it.ID)
	}
}

// questionPrint identifies what the item target asks now, apart from
// whether it was answered; "" when there is no such item. When it was
// asked is part of it: an agent asking the same again under the same id
// asks anew.
func (e *Engine) questionPrint(s *sess, target string) string {
	s.mu.Lock()
	it, ok := e.log.Get(s.id, target)
	s.mu.Unlock()
	if !ok {
		return ""
	}
	var asked any = it.Approval
	if q := it.Question; q != nil {
		asked = q.Questions
	}
	b, _ := json.Marshal(struct {
		Kind  string
		At    time.Time
		Asked any
	}{it.Kind, it.At, asked})
	return string(b)
}
