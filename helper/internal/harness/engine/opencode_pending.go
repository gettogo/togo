package engine

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/gettogo/togo/helper/internal/harness/source/httpsrc"
)

// The OpenCode 2 stream does not repeat unanswered questions. Read the
// private server's two pending lists once the stream is listening, while
// the history reader still holds live events. A reply or cancellation
// during the read is then mapped after the request, before anyone can
// answer. A missing list is no reason to discard the conversation.
func (s *sess) pendingOpenCode(ctx context.Context, feed, conv string) []json.RawMessage {
	if !s.openCode2() || !validOpenCodeID(conv) || conv == "global" {
		return nil
	}
	s.mu.Lock()
	run := s.feeds[feed]
	ready := run != nil && run.opened && !run.refused && s.held != nil && s.held.feed == feed && !s.held.again
	s.mu.Unlock()
	if !ready {
		return nil
	}
	var records []json.RawMessage
	for _, route := range []struct{ path, prefix, event string }{
		{"form", "frm_", "form.created"},
		{"permission", "per_", "permission.asked"},
	} {
		read, cancel := context.WithTimeout(ctx, time.Second)
		v, _, err := fetchHistory(read, s, "/api/session/"+conv+"/"+route.path, httpsrc.MaxBody)
		cancel()
		if err != nil {
			continue
		}
		body, _ := v.(map[string]any)
		pending, _ := body["data"].([]any)
		for _, p := range pending {
			row, _ := p.(map[string]any)
			id, _ := row["id"].(string)
			// The native id and owner choose both the reply route and
			// its target. Never infer them from the words on screen.
			if row["sessionID"] != conv || !validOpenCodeID(id) || id == route.prefix || !strings.HasPrefix(id, route.prefix) {
				continue
			}
			if route.path == "form" {
				row = map[string]any{"form": row}
			} else if action, _ := row["action"].(string); strings.TrimSpace(action) == "" {
				continue
			}
			b, err := json.Marshal(map[string]any{"type": route.event, "data": row})
			if err == nil && len(b) <= historyRecordMax {
				records = append(records, b)
			}
		}
	}
	return records
}
