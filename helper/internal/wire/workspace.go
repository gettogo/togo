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

// ProjectMark is the same pair of names on a session and its conversation.
type ProjectMark struct {
	Mark string `json:"mark"`
	Tint string `json:"tint"`
}

// SessionProject holds only what the current conversation says about its project.
type SessionProject struct {
	ProjectName string       `json:"projectName,omitempty"`
	ProjectMark *ProjectMark `json:"projectMark,omitempty"`
}
