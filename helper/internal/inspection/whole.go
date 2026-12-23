package inspection

import (
	"github.com/gettogo/togo/helper/internal/harness/redact"
	"github.com/gettogo/togo/helper/internal/wire"
)

// NotWhole goes to a person whose answer would let run what they were not
// shown.
const NotWhole = "Part of this request is not shown here, so it can only be denied here. Answer it in the terminal to allow it."

// Whole reports a request a person was shown enough of to agree to: its
// target is named, none of it is cut off, and it is not hidden altogether.
// Text with only a part of it hidden is still whole. Where a command runs
// is judged by PlaceCut (PlaceOf). A request with no
// inspection is a question, or comes from before inspections.
func Whole(i *wire.Inspection) bool {
	return i == nil || i.Source != wire.SourceMissing && i.OmittedBytes == 0 && !(i.Redacted && i.Text == redact.Marker) && !i.PlaceCut
}

// MayAnswer is the one rule every way of answering a request follows,
// whatever the client offered: one that is not whole takes a deny alone.
func MayAnswer(i *wire.Inspection, deny bool) bool { return deny || Whole(i) }
