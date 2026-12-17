package preview

import (
	"encoding/json"
	"fmt"

	"github.com/gettogo/togo/helper/internal/wire"
)

// conversationsSeen counts the conversations the workspace snapshot
// reports for seated sessions: every managed session gets an item whose
// sessionId is the daemon's own, so counting distinct sessionIds tells
// the poller when the engine has caught up with the seeding.
func (p *Preview) conversationsSeen() (int, error) {
	seen := map[string]bool{}
	mine := map[string]bool{}
	for _, id := range p.created {
		mine[id] = true
	}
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
		if err := p.conn.call(wire.MethodWorkspaceRead, params, &out); err != nil {
			return 0, err
		}
		for _, raw := range out.Items {
			var rec struct {
				Kind      string `json:"kind"`
				SessionID string `json:"sessionId"`
			}
			if json.Unmarshal(raw, &rec) == nil && mine[rec.SessionID] {
				seen[rec.SessionID] = true
			}
		}
		if out.Next == "" {
			break
		}
		page = out.Next
		if page == "" {
			return 0, fmt.Errorf("snapshot paging without a cursor")
		}
	}
	return len(seen), nil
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
