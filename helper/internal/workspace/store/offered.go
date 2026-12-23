package store

import (
	"encoding/json"

	"github.com/gettogo/togo/helper/internal/wire/workspace"
)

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
		u.Unanswerable = "Part of this request is not shown here. Look at it and answer it in the terminal."
	}
	return u
}

// sameChoices reports whether u offers what was does, told better or held
// back: a role or a detail the older record lacks, or, for a request not
// shown whole, only the choices such a request takes, if any. Nothing was
// asked anew then.
func (u RequestUpdate) sameChoices(was string) bool {
	now, held := u.Choices, !u.Action.Whole()
	if held && u.ResponseMode == "terminal" {
		return true
	}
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
