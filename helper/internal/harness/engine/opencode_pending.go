package engine

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/source/httpsrc"
)

// A list proves absence only for its own session and kind. The store
// persists digests of both the list and the item, never the answer.
type httpAnswers interface {
	BeginHTTPAnswer(ctx context.Context, session, scope string) (func(), error)
	ReconcileHTTPAnswers(session, scope string, pending []string)
}

func openCodeScope(target string) string {
	id, owner, ok := strings.Cut(target, "~")
	if !ok || !validOpenCodeID(owner) || !validOpenCodeID(id) {
		return ""
	}
	for _, prefix := range []string{"frm_", "per_"} {
		if strings.HasPrefix(id, prefix) && id != prefix {
			return prefix + owner
		}
	}
	return ""
}

type pendingList struct{ path, prefix, event string }

var openCodeLists = []pendingList{
	{"form", "frm_", "form.created"},
	{"permission", "per_", "permission.asked"},
}

// The OpenCode 2 stream does not repeat unanswered questions. Read the
// private server's two pending lists once the stream is listening, while
// the history reader still holds live events. A reply or cancellation
// during the read is then mapped after the request, before anyone can
// answer. A missing list is no reason to discard the conversation.
func (s *sess) pendingOpenCode(ctx context.Context, feed, conv string, lists []pendingList) ([]json.RawMessage, []pendingList) {
	if !s.openCode2() || !validOpenCodeID(conv) || conv == "global" {
		return nil, nil
	}
	s.mu.Lock()
	run := s.feeds[feed]
	ready := run != nil && run.opened && !run.refused && s.held != nil && s.held.feed == feed && !s.held.again
	s.mu.Unlock()
	if !ready {
		return nil, lists
	}
	var records []json.RawMessage
	var missing []pendingList
	for _, route := range lists {
		read, cancel := context.WithTimeout(ctx, time.Second)
		v, _, err := fetchHistory(read, s, "/api/session/"+conv+"/"+route.path, httpsrc.MaxBody)
		cancel()
		if err != nil {
			missing = append(missing, route)
			continue
		}
		body, _ := v.(map[string]any)
		pending, complete := body["data"].([]any)
		var live []string
		for _, p := range pending {
			row, _ := p.(map[string]any)
			id, _ := row["id"].(string)
			// The native id and owner choose both the reply route and
			// its target. Never infer them from the words on screen.
			if row["sessionID"] != conv || !validOpenCodeID(id) || id == route.prefix || !strings.HasPrefix(id, route.prefix) {
				complete = false
				continue
			}
			live = append(live, strconv.Quote(id+"~"+conv))
			if route.path == "form" {
				row = map[string]any{"form": row}
			} else if action, _ := row["action"].(string); strings.TrimSpace(action) == "" {
				complete = false
				continue
			}
			b, err := json.Marshal(map[string]any{"type": route.event, "data": row})
			if err == nil && len(b) <= historyRecordMax {
				records = append(records, b)
			} else {
				complete = false
			}
		}
		if !complete {
			missing = append(missing, route)
		} else {
			if store, ok := s.e.cfg.Approvals.(httpAnswers); ok {
				store.ReconcileHTTPAnswers(s.id, route.prefix+conv, live)
			}
		}
	}
	return records, missing
}

// Retry only the unavailable lists. Use the same ordering as the initial
// read: map the snapshot first, then every live update that raced it.
// Never replay the history or reset the mapper to retry a list.
type pendingRetry struct{ run *feedRun }

func (s *sess) retryPendingLocked(mapper, feed, conv string, gen uint64, lists []pendingList, delay time.Duration) {
	r := &pendingRetry{run: s.feeds[feed]}
	s.histGate.pending = r
	time.AfterFunc(delay, func() {
		s.mu.Lock()
		if s.histGate.pending != r || s.ctx.Err() != nil {
			s.mu.Unlock()
			return
		}
		if s.convGen != gen || s.conv != "" && s.conv != conv {
			s.histGate.pending = nil
			s.mu.Unlock()
			return
		}
		if r.run == nil || r.run != s.feeds[feed] || s.held != nil {
			s.mu.Unlock()
			return
		}
		held := &heldRecords{feed: feed}
		s.held = held
		s.mu.Unlock()

		records, missing := s.pendingOpenCode(s.ctx, feed, conv, lists)
		s.mu.Lock()
		defer s.mu.Unlock()
		defer s.historyChangedLocked()
		s.held = nil
		if s.ctx.Err() != nil {
			return
		}
		if s.convGen == gen && r.run == s.feeds[feed] {
			for _, data := range records {
				s.recordLocked(mapper, harness.Record{Source: feed, At: s.e.cfg.Now(), Data: s.e.red.JSON(data)})
			}
		}
		for _, rec := range held.recs {
			s.recordLocked(mapper, rec)
		}
		s.histGate.pending = nil
		if s.convGen == gen && len(missing) > 0 && r.run == s.feeds[feed] {
			s.retryPendingLocked(mapper, feed, conv, gen, missing, min(2*delay, 30*time.Second))
		}
	})
}
