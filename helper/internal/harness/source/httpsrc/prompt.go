package httpsrc

import (
	"context"
	"encoding/json"
	"net/url"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/source"
	"github.com/gettogo/togo/helper/internal/harness/spec"
)

// OpenCodeIntake follows the same newest-first history the adapter reads.
// Neither an SSE id nor the mapper's progress is a message cursor. Walk
// back to the exact pre-write message. A missing page cannot prove a send.
func OpenCodeIntake(ctx context.Context, env harness.Env, session string, a source.End, text string) (source.PromptIntake, error) {
	var none source.PromptIntake
	if session == "" || a.Feed != "events" || a.Empty != (a.Native == "") || a.Conversation != "" && session != a.Conversation ||
		a.Conversation == "" && (!a.Empty || a.MissingAt.IsZero()) {
		return none, source.ErrNoEnd
	}
	path := "/api/session/" + url.PathEscape(session) + "/message?limit=200&"
	query := "order=desc"
	seen := map[string]bool{}
	// Each mark identifies its own interval, with one admissible position:
	// the unique matching prompt after that mark.
	found := source.PromptIntake{Native: session, Position: 1}
	otherPrompt := false
	for range 8 {
		raw, err := Do(ctx, env, spec.HTTP{Path: path + query})
		if err != nil {
			return none, source.ErrPromptPending
		}
		var page struct {
			Data []struct {
				ID, Type, Text string
				Time           struct{ Created int64 }
			}
			Cursor struct{ Next string }
		}
		if json.Unmarshal(raw, &page) != nil || page.Data == nil {
			return none, source.ErrNoEnd
		}
		reached := false
		for _, m := range page.Data {
			if m.ID == "" || m.Type == "" || seen[m.ID] {
				return none, source.ErrNoEnd
			}
			seen[m.ID] = true
			if m.ID == a.Native {
				reached = true
				break
			}
			if m.Type != "user" {
				continue
			}
			if m.Text != text {
				otherPrompt = true
				continue
			}
			if found.ID != "" {
				return none, source.ErrNoEnd
			}
			// With no conversation before Enter require the entire new history,
			// attributed by the private endpoint, and a user row newer than the cut.
			if a.Conversation == "" && m.Time.Created <= a.MissingAt.UnixMilli() {
				return none, source.ErrNoEnd
			}
			found.ID = m.ID
		}
		if reached || page.Cursor.Next == "" {
			if (!reached && !a.Empty) || (found.ID == "" && otherPrompt) {
				return none, source.ErrNoEnd
			}
			if found.ID == "" {
				return none, source.ErrPromptPending
			}
			return found, nil
		}
		query = "cursor=" + url.QueryEscape(page.Cursor.Next)
	}
	return none, source.ErrNoEnd
}
