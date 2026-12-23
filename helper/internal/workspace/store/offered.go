package store

import (
	"encoding/json"

	"github.com/gettogo/togo/helper/internal/wire/workspace"
)

// TerminalChoice stands in a request that has no choice to offer here.
var TerminalChoice = workspace.Choice{ID: "terminal", Label: "Answer in the terminal"}

// notShown is why a request not shown whole, with no deny to offer, is
// answered in the terminal.
const notShown = "Part of this request is not shown here. Look at it and answer it in the terminal."

// asOffered keeps live for a request that takes at least one of its
// choices, or its form, as things are (mayAnswer). Any other is the
// terminal's and says why, so a client never shows a live request with
// nothing to press.
func (u RequestUpdate) asOffered() RequestUpdate {
	takes := len(u.Action.Offered(u.Choices)) > 0
	if u.Form != nil {
		takes = u.Action.Whole()
	}
	if u.State != "open" || u.ResponseMode != "live" || u.Unanswerable == "" && takes {
		return u
	}
	u.ResponseMode = "terminal"
	if u.Unanswerable == "" {
		u.Unanswerable = notShown
	}
	return u
}

// nothingLeft reports that u, not shown whole, has no choice of the agent's
// to offer now. The record keeps the ones it holds then: a choice someone
// picked is compared with its own wording once it is offered again.
func (u RequestUpdate) nothingLeft() bool {
	return !u.Action.Whole() && u.ResponseMode == "terminal" && len(u.Choices) == 1 && u.Choices[0] == TerminalChoice
}

// sameChoices reports whether u offers what was does, told better or held
// back: a role or a detail the older record lacks, or, for a request not
// shown whole, only the choices such a request takes. Nothing was asked
// anew then.
func (u RequestUpdate) sameChoices(was string) bool {
	now, held := u.Choices, !u.Action.Whole()
	var old []workspace.Choice
	if json.Unmarshal([]byte(was), &old) != nil {
		return false
	}
	i := 0
	for _, o := range old {
		if i == len(now) || now[i].ID != o.ID {
			if !held {
				return false
			}
			continue
		}
		n := now[i]
		i++
		text := func(c workspace.Choice) bool { return c.AcceptsText != nil && *c.AcceptsText }
		if n.Label != o.Label || text(n) != text(o) || o.Role != "" && n.Role != o.Role || o.Detail != "" && n.Detail != o.Detail {
			return false
		}
	}
	return i == len(now)
}
