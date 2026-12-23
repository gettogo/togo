package approval

import (
	"github.com/gettogo/togo/helper/internal/inspection"
	"github.com/gettogo/togo/helper/internal/wire"
)

// ErrNotWhole refuses an answer that would let run what the person was not
// shown.
var ErrNotWhole = invalid(inspection.NotWhole)

// ErrPlaceNotShown refuses the same from a client that does not show where
// the command runs, when that is not where the person would think.
var ErrPlaceNotShown = invalid(inspection.NotShownPlace)

// refusal is why d may not go to a request with inspection i, nil when it
// may. placed says the client shows where a command runs.
func refusal(i *wire.Inspection, d wire.Decision, opt *wire.Option, placed bool) error {
	switch {
	case i != nil && i.Elsewhere && !placed && !mayDecide(&wire.Inspection{Source: wire.SourceMissing}, d, opt):
		return ErrPlaceNotShown
	case !mayDecide(i, d, opt):
		return ErrNotWhole
	}
	return nil
}

// mayDecide is inspection.MayAnswer for a decision: opt is the choice d
// picked, nil for words and for a deny without one.
func mayDecide(i *wire.Inspection, d wire.Decision, opt *wire.Option) bool {
	return inspection.MayAnswer(i, d.Kind == wire.DecisionDeny || opt != nil && opt.Role == wire.RoleDeny)
}
