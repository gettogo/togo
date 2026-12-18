package terminal

import (
	"github.com/gettogo/togo/helper/internal/wire"
	"github.com/gettogo/togo/helper/internal/wire/workspace"
)

// QuestionAction keeps the answer route independent of what the agent
// wants permission to run or change. The display and final reread use
// the same inspection, including provenance and missing bytes.
func QuestionAction(i *wire.Inspection, cwd string) workspace.Action {
	if i == nil {
		return workspace.Action{Kind: "question", Target: folder(cwd)}
	}
	a := approvalAction(wire.Approval{Inspection: i}, cwd)
	a.Kind, a.SubjectKind = "question", a.Kind
	return a
}
