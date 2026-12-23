package approval

import (
	"github.com/gettogo/togo/helper/internal/inspection"
	"github.com/gettogo/togo/helper/internal/wire"
)

// ErrNotWhole refuses an answer that would let run what the person was not
// shown.
var ErrNotWhole = invalid(inspection.NotWhole)

// mayDecide is inspection.MayAnswer for a decision: opt is the choice d
// picked, nil for words and for a deny without one.
func mayDecide(i *wire.Inspection, d wire.Decision, opt *wire.Option) bool {
	return inspection.MayAnswer(i, d.Kind == wire.DecisionDeny || opt != nil && opt.Role == wire.RoleDeny)
}
