package store

import (
	"encoding/json"
	"slices"

	"github.com/gettogo/togo/helper/internal/wire/workspace"
)

// Some routes take one of a question's choices and nothing else, while the
// agent's question allows more: other words, or no answer. The record
// keeps the question as asked, which is what an answer's last look compares
// with the agent's, and beside it the choices the route takes (picks).
// Readers get only those while the request can still be answered.

// PickOne is why an answer that is none of the picks is refused.
const PickOne = "Only one of the choices can be sent from here. Anything else is answered in the terminal."

func encodePicks(ids []string) (string, error) {
	if len(ids) == 0 {
		return "", nil
	}
	return encodeJSON(ids)
}

// picks is what the route of r takes, nil when it takes all r allows or r
// is over: how one ended is told against the question as asked.
func (r requestRow) picks() []string {
	if r.State != "open" && r.State != "claimed" && r.State != stateUncertain {
		return nil
	}
	return decodePicks(r.Picks)
}

func decodePicks(text string) []string {
	var ids []string
	if text == "" || json.Unmarshal([]byte(text), &ids) != nil {
		return nil
	}
	return ids
}

// pickable is choices without what the route does not take.
func (r requestRow) pickable(choices []workspace.Choice) []workspace.Choice {
	ids := r.picks()
	if ids == nil {
		return choices
	}
	return slices.DeleteFunc(choices, func(c workspace.Choice) bool {
		return c.AcceptsText != nil && *c.AcceptsText || !slices.Contains(ids, c.ID)
	})
}

// takesPick reports whether in is one of the picks, when r has them.
func (r requestRow) takesPick(in Answer) bool {
	ids := r.picks()
	if ids == nil {
		return true
	}
	pick := in.ChoiceID
	if in.Answers != nil {
		if len(*in.Answers) != 1 || len((*in.Answers)[0].OptionIDs) != 1 || (*in.Answers)[0].Text != "" {
			return false
		}
		pick = (*in.Answers)[0].OptionIDs[0]
	}
	return in.Text == "" && slices.Contains(ids, pick)
}
