package engine

import "github.com/gettogo/togo/helper/internal/harness"

type questionKeeper interface {
	QuestionInDoubt(session, print string) bool
	QuestionClosed(session, print string)
}

// The watcher can link a different approval after a restart. Its id
// and the availability of the answer action are local to this helper.
// The agent's item, time and questions identify what was on screen.
func questionIdentity(it harness.Item) string {
	body := *it.Question
	body.RequestID, body.Answerable = "", nil
	it.Question = &body
	return printOf(it)
}

func (e *Engine) questionInDoubt(session, print string) bool {
	store, ok := e.cfg.Approvals.(questionKeeper)
	return ok && store.QuestionInDoubt(session, print)
}
