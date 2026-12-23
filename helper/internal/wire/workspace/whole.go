package workspace

import (
	"github.com/gettogo/togo/helper/internal/harness/redact"
	"github.com/gettogo/togo/helper/internal/wire"
)

// Whole reports whether a person shown a was shown enough to agree to it:
// its target is named, none of it is cut off and it is not hidden
// altogether. Text with only a part of it hidden is still whole; Redacted
// says so beside it. An action without a source comes from a reader that
// does not inspect targets, and is judged elsewhere.
func (a Action) Whole() bool {
	return a.Source != wire.SourceMissing && a.OmittedBytes == 0 && !a.Hidden()
}

// Hidden reports a target of which nothing but the marker is left. The
// engine takes such a request back from every device.
func (a Action) Hidden() bool {
	text := a.Target
	if a.Command != "" {
		text = a.Command
	}
	return a.Redacted && text == redact.Marker
}

// Offered is what of choices an answer to a may pick: all of them, only a
// deny when a is not whole, and none when it is hidden altogether.
func (a Action) Offered(choices []Choice) []Choice {
	switch {
	case a.Whole():
		return choices
	case a.Hidden():
		return nil
	}
	var deny []Choice
	for _, c := range choices {
		if c.Role == RoleDeny && (c.AcceptsText == nil || !*c.AcceptsText) {
			deny = append(deny, c)
		}
	}
	return deny
}
