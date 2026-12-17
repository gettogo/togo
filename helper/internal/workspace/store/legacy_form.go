package store

import (
	"context"
	"encoding/json"

	"github.com/gettogo/togo/helper/internal/wire/workspace"
)

// A single explicit pick can still answer an optional or defaulted field.
// Only a form client can leave it out or confirm a default as displayed.
// Compare with the stored choices as well: never offer a synthetic Reply
// or a pick the complete form cannot take.
func (r requestRow) legacyPicks() []workspace.Choice {
	var f workspace.Form
	var choices []workspace.Choice
	if json.Unmarshal([]byte(r.Form), &f) != nil || !f.AllowsLegacyPick() ||
		json.Unmarshal([]byte(r.Choices), &choices) != nil {
		return nil
	}
	options := f.Questions[0].Options
	picks := choices[:0]
	for _, c := range choices {
		if c.AcceptsText != nil && *c.AcceptsText {
			continue
		}
		if len(picks) >= len(options) || c.ID != options[len(picks)].ID {
			return nil
		}
		picks = append(picks, c)
	}
	if len(picks) != len(options) {
		return nil
	}
	return picks
}

// This extra read is only for an older stream with a pending request
// and no ordinary scalar answer. Use the same check as the request
// projection and admission, including when several requests are open.
func legacyFormOpen(q querier, ctx context.Context, conversation string) (bool, error) {
	rows, err := q.QueryContext(ctx, `SELECT form,choices FROM request WHERE conversation=? AND state='open' AND mode='live' AND form<>''`, conversation)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var r requestRow
		if err := rows.Scan(&r.Form, &r.Choices); err != nil {
			return false, err
		}
		if len(r.legacyPicks()) > 0 {
			return true, nil
		}
	}
	return false, rows.Err()
}

// The store validated the complete observation before calling this.
// Keep the choice on the older projection only when it is unambiguous.
func (r requestRow) observedPick(answers *[]workspace.FieldAnswer) string {
	if answers == nil || len(*answers) != 1 {
		return ""
	}
	a := (*answers)[0]
	if a.Text != "" || len(a.OptionIDs) != 1 {
		return ""
	}
	for _, pick := range r.legacyPicks() {
		if pick.ID == a.OptionIDs[0] {
			return pick.ID
		}
	}
	return ""
}
