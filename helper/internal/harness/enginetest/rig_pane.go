package enginetest

import (
	"context"

	"github.com/gettogo/togo/helper/internal/harness/engine"
)

// pane is the session's pane: the rig's terminal, started with the
// command the options give.
func (r *Rig) pane(context.Context, string) (engine.PaneInfo, error) {
	return engine.PaneInfo{TTY: TTY, Command: r.Opt.PaneCommand}, nil
}
