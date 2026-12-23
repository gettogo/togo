package engine

import (
	"errors"

	"github.com/gettogo/togo/helper/internal/approval"
	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/inspection"
	"github.com/gettogo/togo/helper/internal/wire"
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

// mayAnswer reports whether q takes the answer sent: a permission not shown
// whole only its deny. One that runs no command has no target that could be
// missing; its dialog is what a person goes by (NotCommand).
func mayAnswer(q *harness.QuestionBody, sent map[string][]string) bool {
	if i := q.Inspection; q.NotCommand != "" && i != nil && i.Source == wire.SourceMissing {
		return true
	}
	return inspection.MayAnswer(q.Inspection, denies(q, sent))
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
