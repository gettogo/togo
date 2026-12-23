package engine

import (
	"errors"

	"github.com/gettogo/togo/helper/internal/approval"
	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/inspection"
)

// refusedByRequest is the result of an answer that the request on screen
// did not take.
func refusedByRequest(err error) harness.ActionResult {
	res := harness.ActionResult{Result: harness.ResultFailed, Message: "The answer was not accepted"}
	if errors.Is(err, approval.ErrNotWhole) {
		res.Message = inspection.NotWhole
	}
	return res
}

// denies reports an answer that is the deny of permission q and nothing
// more: one question, its one value the id of the choice that denies.
func denies(q *harness.QuestionBody, sent map[string][]string) bool {
	if q.Deny == "" || len(q.Questions) != 1 || len(sent) != 1 {
		return false
	}
	v := sent[q.Questions[0].ID]
	return len(v) == 1 && v[0] == q.Deny
}
