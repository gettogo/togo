package local

import "github.com/gettogo/togo/helper/internal/wire"

// commandAsker is an approval store that ties a permission dialog to the
// exact command the agent is about to run, which its hook names before
// the dialog is drawn.
type commandAsker interface {
	CommandAsked(sessionID, command string)
}

// editAsker is an approval store that ties a file dialog to the exact
// change the agent is about to make, the same way.
type editAsker interface {
	EditAsked(sessionID string, e wire.FileEdit)
}

// toolAsked hands the approval store what a tool hook named.
func (h *Handlers) toolAsked(id string, ev wire.HookEvent) {
	if a, ok := h.Approvals.(commandAsker); ok && ev.Data.Input != "" {
		a.CommandAsked(id, ev.Data.Input)
	}
	if a, ok := h.Approvals.(editAsker); ok && ev.Data.Edit != nil {
		a.EditAsked(id, *ev.Data.Edit)
	}
}
