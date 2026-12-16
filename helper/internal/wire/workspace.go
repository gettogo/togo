package wire

// The workspace methods run on a dedicated stream after both hellos agree.
const (
	CapWorkspace           = "workspace.v1"
	MethodWorkspaceOpen    = "workspace.open"
	MethodWorkspaceFollow  = "workspace.follow"
	MethodWorkspaceRead    = "workspace.read"
	MethodWorkspaceCommand = "workspace.command"
	MethodWorkspaceEvent   = "workspace.event"
)

// WorkspaceConflictReason limits the additional -32006 reasons to opted-in streams.
func WorkspaceConflictReason(negotiated bool, reason string) bool {
	switch reason {
	case "command_id_reused", "cursor_expired", "page_expired", "epoch_changed":
		return negotiated
	}
	return false
}
