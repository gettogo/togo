package detect

import (
	"regexp"

	"github.com/gettogo/togo/helper/internal/wire"
)

// What a prompt says is not always what a yes to it allows. A plan is
// drawn above its own question, as far as the pane is high. Prompt has
// only the question, so such a prompt is marked: Unshown.

// planTitle are the questions agents ask under a plan of theirs, as
// recorded: Copilot CLI, Cursor CLI, Kimi Code, Droid and Claude Code. An
// agent's question in words of its own never reads like them whole.
var planTitle = regexp.MustCompile(`^(Plan Ready for Review|Ready to build\?|(▶ )?Ready to build with this plan\?|Propose Specification( .*)?|(.* )?Would you like to proceed\?)$`)

// unshown reports whether approving p allows something p does not hold.
func unshown(p Prompt) bool {
	approves := false
	for _, o := range p.Options {
		approves = approves || o.Role == wire.RoleApprove || o.Role == wire.RoleApproveAlways
	}
	if !approves {
		return false
	}
	return planTitle.MatchString(p.Title) && (p.Subject == nil || p.Subject.Kind != wire.SubjectCommand)
}
