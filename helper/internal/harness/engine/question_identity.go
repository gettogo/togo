package engine

import (
	"strconv"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
)

type questionKeeper interface {
	QuestionInDoubt(session, print string) bool
	QuestionClosed(session, print string)
}

// The store scopes marks to a session. Use only the agent's item id and
// recorded time here. An update can render the same question differently.
// The live pin still compares the entire question with printOf.
func questionIdentity(it harness.Item) string {
	if it.Question.ReplyIdentity != "" {
		return "rpc:" + it.Question.ReplyIdentity
	}
	id := strconv.Quote(it.ID)
	if it.Question.UnrecordedTime || it.At.IsZero() {
		return id
	}
	return id + "@" + it.At.UTC().Format(time.RFC3339Nano)
}

func (e *Engine) questionInDoubt(session, print string) bool {
	store, ok := e.cfg.Approvals.(questionKeeper)
	return ok && store.QuestionInDoubt(session, print)
}
