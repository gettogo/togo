package workspace

import (
	"github.com/gettogo/togo/helper/internal/inspection"
	"github.com/gettogo/togo/helper/internal/wire"
)

// Whole reports whether a person shown a was shown enough to agree to it:
// its target is named, none of it is cut off, it is not hidden
// altogether, and where a command runs can be agreed to. Text with only a
// part of it hidden is still whole; Redacted says so beside it. An action
// without a source comes from a reader that does not inspect targets, and
// is judged elsewhere.
func (a Action) Whole() bool {
	return inspection.Whole(a.inspected())
}

// inspected is a's target as the rule every answer follows reads it.
func (a Action) inspected() *wire.Inspection {
	text := a.Target
	if a.Command != "" {
		text = a.Command
	}
	return &wire.Inspection{Text: text, Source: a.Source, OmittedBytes: a.OmittedBytes, Redacted: a.Redacted, Place: a.Place}
}

// WithoutPlace is a as a client that does not show where a command runs is
// sent it, and without the mark that came with it: one whose place it
// would have to show comes as cut, and takes a deny.
func (a Action) WithoutPlace() Action {
	if a.Place.Unseen(a.Elsewhere) {
		a.OmittedBytes = max(1, a.OmittedBytes)
	}
	a.Place, a.OmittedUnknown = wire.Place{}, false
	return a
}

// Hidden reports a target of which nothing but the marker is left. The
// engine takes such a request back from every device.
func (a Action) Hidden() bool {
	return inspection.TerminalOnly(a.inspected())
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
