package engine

import (
	"context"
	"encoding/json"
	"sync"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/panelock"
)

// Every answer to a session goes out under the session's answer lock
// (panelock.AcquireAnswers), the same lock the approvals store takes for
// the Lock Screen and the Watch, and the workspace for its answers. Under
// it the request is checked once more: an answer this process already sent
// to the same question is not sent a second time, even while the agent has
// not yet recorded the first. A hook reply or a server call has no screen
// to look at, so without this two devices could both answer.

// answeredHere remembers, per session and target, the question an answer
// was sent to: the target alone is not enough, as an agent may ask again
// under an id it used before.
var answeredHere sync.Map // session + "\x00" + target -> question fingerprint

func (e *Engine) answerLocked(ctx context.Context, s *sess, req harness.ActionRequest) (harness.ActionResult, error) {
	ctx, release, err := panelock.AcquireAnswers(ctx, s.id)
	if err != nil {
		return harness.ActionResult{}, err
	}
	defer release()
	// What Act refuses before anything else, it still refuses first.
	if _, ok := s.ad.Actions[req.Action]; !ok {
		return e.Act(ctx, req)
	}
	if _, err := checkArgs(req.Args); err != nil {
		return harness.ActionResult{}, err
	}
	key := s.id + "\x00" + req.Target
	print := e.questionPrint(s, req.Target)
	if was, ok := answeredHere.Load(key); ok && was == print {
		return harness.ActionResult{Result: harness.ResultFailed, Message: "The question was already answered"}, nil
	}
	res, err := e.Act(ctx, req)
	if err == nil && res.Result == harness.ResultApplied {
		answeredHere.Store(key, print)
	}
	return res, err
}

// questionPrint identifies what the item target asks now, apart from
// whether it was answered.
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
		Asked any
	}{it.Kind, asked})
	return string(b)
}
