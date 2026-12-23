package detect

import (
	"regexp"
	"strings"

	"github.com/gettogo/togo/helper/internal/wire"
)

// What a prompt says is not always what a yes to it allows. A plan is
// drawn above its own question, and a change to a file above its name, as
// far as the pane is high. Prompt has neither, only the question or the
// path, so such a prompt is marked: Unshown.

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
	if planTitle.MatchString(p.Title) {
		return p.Subject == nil || p.Subject.Kind != wire.SubjectCommand
	}
	if p.Kind != KindPermission {
		return false
	}
	if p.Subject != nil {
		// Cline's preview names the file as plain text.
		return p.Subject.Kind == wire.SubjectFile || p.Subject.Kind == wire.SubjectText && fileChange(p)
	}
	return droidChange.MatchString(p.Title)
}

// droidChange is the header of Droid's preview of a change:
// "Create hello.txt: (+1 added)".
var droidChange = regexp.MustCompile(`: \([+-]\d+ \w+`)

// fileChange reports Cline's permission for anything but a command.
func fileChange(p Prompt) bool {
	return p.Title == "Approve tool call?" && !strings.HasPrefix(p.Subject.Text, "$ ")
}
