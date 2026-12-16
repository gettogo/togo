package httpsrc

import (
	"context"
	"encoding/json"
	"net/url"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/source"
	"github.com/gettogo/togo/helper/internal/harness/spec"
)

// MessagesEnd samples the latest persisted OpenCode message. The SSE
// connection can be behind, and its event IDs do not name history rows.
func MessagesEnd(ctx context.Context, env harness.Env, session string, v2 bool) (string, error) {
	path := "/session/" + url.PathEscape(session) + "/message?limit=1"
	if v2 {
		path = "/api" + path + "&order=desc"
	}
	raw, err := Do(ctx, env, spec.HTTP{Path: path})
	if err != nil {
		return "", source.ErrNoEnd
	}
	type entry struct {
		ID   string
		Info struct{ ID, SessionID string }
	}
	var rows []entry
	if v2 {
		var page struct{ Data []entry }
		err = json.Unmarshal(raw, &page)
		rows = page.Data
	} else {
		err = json.Unmarshal(raw, &rows)
	}
	if err != nil || rows == nil {
		return "", source.ErrNoEnd
	}

	if len(rows) == 0 {
		return "", nil
	}
	id := rows[0].ID
	if !v2 {
		info := rows[len(rows)-1].Info
		if info.SessionID != session {
			return "", source.ErrNoEnd
		}
		id = info.ID
	}
	if id == "" {
		return "", source.ErrNoEnd
	}
	return id, nil
}
