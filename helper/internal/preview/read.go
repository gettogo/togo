package preview

import (
	"encoding/json"
	"fmt"

	"github.com/gettogo/togo/helper/internal/wire"
)

// messagesOf counts, per seated session, the message items the
// workspace snapshot reports for it. A conversation appearing is not
// enough - the engine catches up in rounds and a row can sit loading -
// so readiness means every session has at least one message the window
// could show. Messages hang off conversation ids, not session ids, so
// the snapshot is read twice: conversation items give the mapping,
// message items are counted through it.
func (p *Preview) messagesOf() (map[string]int, error) {
	return snapshotMessageCounts(p.conn, p.created)
}

// snapshotMessageCounts reads the whole snapshot page by page over cl
// and counts message items per wanted session id.
func snapshotMessageCounts(cl *client, wanted []string) (map[string]int, error) {
	counts := map[string]int{}
	for _, id := range wanted {
		counts[id] = 0
	}
	convOf := map[string]string{} // conversation id -> session id
	page := ""
	for {
		var out struct {
			Items  []json.RawMessage `json:"items"`
			Cursor string            `json:"cursor"`
			Next   string            `json:"next"`
		}
		params := map[string]any{"view": "snapshot"}
		if page != "" {
			params["page"] = page
		}
		if err := cl.call(wire.MethodWorkspaceRead, params, &out); err != nil {
			return nil, err
		}
		for _, raw := range out.Items {
			var rec struct {
				Kind          string `json:"kind"`
				ID            string `json:"id"`
				SessionID     string `json:"sessionId"`
				ConversationD string `json:"conversationId"`
			}
			if json.Unmarshal(raw, &rec) != nil {
				continue
			}
			switch rec.Kind {
			case "conversation":
				if _, mine := counts[rec.SessionID]; mine {
					convOf[rec.ID] = rec.SessionID
				}
			case "message":
				if sid, mine := convOf[rec.ConversationD]; mine {
					counts[sid]++
				}
			}
		}
		if out.Next == "" {
			break
		}
		page = out.Next
		if page == "" {
			return nil, fmt.Errorf("snapshot paging without a cursor")
		}
	}
	return counts, nil
}

// jobsOf picks the plan an Up call will seat, so the staging check and
// the seating itself agree.
func jobsOf(opt Options) []Job {
	if len(opt.Jobs) > 0 {
		return opt.Jobs
	}
	return DefaultJobs()
}

func hasNonPi(jobs []Job) bool {
	for _, job := range jobs {
		if job.Agent != "pi" {
			return true
		}
	}
	return false
}
