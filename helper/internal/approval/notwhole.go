package approval

import (
	"github.com/gettogo/togo/helper/internal/inspection"
	"github.com/gettogo/togo/helper/internal/wire"
)

// notWhole goes to a person whose answer would let run what they were not
// shown.
const notWhole = "Part of this request is not shown here, so it can only be denied here. Answer it in the terminal to allow it."

// mayDecide holds an answer to what the person was shown, whatever their
// app offered them: a request whose target is missing, cut or hidden takes
// a deny alone. opt is the choice d picked, nil for words and for a deny
// without one. A request with no inspection is a question, or comes from
// before inspections, and is answered as it was.
func mayDecide(i *wire.Inspection, d wire.Decision, opt *wire.Option) bool {
	if i == nil || i.Source != wire.SourceMissing && i.OmittedBytes == 0 && !inspection.TerminalOnly(i) {
		return true
	}
	return d.Kind == wire.DecisionDeny || opt != nil && opt.Role == wire.RoleDeny
}
