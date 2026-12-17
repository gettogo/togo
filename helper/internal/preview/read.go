package preview

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/gettogo/togo/helper/internal/wire"
)

// rowState is what the workspace snapshot shows of one seated session's
// online conversation: how many messages, the phase of its last run and
// how many open requests; online counts that session's online
// conversations, which must be exactly one.
type rowState struct {
	online  int
	msgs    int
	last    string
	lastAt  time.Time
	asks    int
	convID  string
	hasRuns bool
}

// snapshotRows reads the whole snapshot page by page over cl and judges
// it per wanted session id (rowsOf).
func snapshotRows(cl *client, wanted []string) (map[string]*rowState, error) {
	var items []json.RawMessage
	page := ""
	for {
		var out struct {
			Items []json.RawMessage `json:"items"`
			Next  string            `json:"next"`
		}
		params := map[string]any{"view": "snapshot"}
		if page != "" {
			params["page"] = page
		}
		if err := cl.call(wire.MethodWorkspaceRead, params, &out); err != nil {
			return nil, err
		}
		items = append(items, out.Items...)
		if out.Next == "" {
			break
		}
		page = out.Next
	}
	return rowsOf(items, wanted), nil
}

// rowsOf sums up, per wanted session id, what a window shows of its one
// online conversation. An offline or ended double of the same session
// does not count, and only the last run - by its start - says how the
// conversation stands: an earlier finished run is not readiness while a
// later one still runs.
func rowsOf(items []json.RawMessage, wanted []string) map[string]*rowState {
	rows := map[string]*rowState{}
	for _, id := range wanted {
		rows[id] = &rowState{}
	}
	type rec struct {
		Kind           string    `json:"kind"`
		ID             string    `json:"id"`
		SessionID      string    `json:"sessionId"`
		ConversationID string    `json:"conversationId"`
		Availability   string    `json:"availability"`
		Phase          string    `json:"phase"`
		State          string    `json:"state"`
		StartedAt      time.Time `json:"startedAt"`
	}
	recs := make([]rec, 0, len(items))
	for _, raw := range items {
		var r rec
		if json.Unmarshal(raw, &r) == nil {
			recs = append(recs, r)
		}
	}
	convOf := map[string]*rowState{} // online conversation id -> its row
	for _, r := range recs {
		row := rows[r.SessionID]
		if row == nil || r.Kind != "conversation" || r.Availability != "online" {
			continue
		}
		row.online++
		row.convID = r.ID
		convOf[r.ID] = row
	}
	for _, r := range recs {
		row := convOf[r.ConversationID]
		if row == nil || row.convID != r.ConversationID {
			continue
		}
		switch r.Kind {
		case "message":
			row.msgs++
		case "run":
			if !row.hasRuns || !r.StartedAt.Before(row.lastAt) {
				row.last, row.lastAt, row.hasRuns = r.Phase, r.StartedAt, true
			}
		case "request":
			if r.State == "open" {
				row.asks++
			}
		}
	}
	return rows
}

// endPhase is the run phase a job's plan ends in.
func endPhase(special string) string {
	switch special {
	case "failed":
		return "failed"
	case "stopped":
		return "stopped"
	case "question":
		return ""
	}
	return "completed"
}

// readyGaps names every job the record does not show as planned yet:
// its messages, its planned end state, and the one open question on the
// question row and on no other.
func readyGaps(jobs []Job, titles []string, created []string, rows map[string]*rowState) []string {
	var gaps []string
	for i, id := range created {
		if i >= len(jobs) {
			break
		}
		job, row := jobs[i], rows[id]
		name := fmt.Sprintf("%s/%s %q", job.Agent, job.Project, titles[i])
		switch {
		case row == nil:
			gaps = append(gaps, name+" is not in the record")
		case row.online != 1:
			gaps = append(gaps, fmt.Sprintf("%s has %d online conversations, not one", name, row.online))
		case row.msgs == 0:
			gaps = append(gaps, name+" has no messages")
		case job.Special == "question" && row.asks != 1:
			gaps = append(gaps, fmt.Sprintf("%s has %d open questions, not its one", name, row.asks))
		case job.Special != "question" && row.asks != 0:
			gaps = append(gaps, name+" has an open question it was not planned with")
		case endPhase(job.Special) != "" && row.last != endPhase(job.Special):
			gaps = append(gaps, fmt.Sprintf("%s: its last run is %q, not %s", name, row.last, endPhase(job.Special)))
		}
	}
	return gaps
}

// titlesOf is the planned title of every job.
func titlesOf(jobs []Job) []string {
	out := make([]string, len(jobs))
	for i := range jobs {
		if i < len(Stories) {
			out[i] = Stories[i].Title
		}
	}
	return out
}

// WaitReady polls the workspace view until every seated job shows what
// its plan promises - its messages, its planned end state, and the one
// planned question open - and names the jobs still short when the
// budget runs out. Someone waiting on this is waiting to open a window,
// so the budget is two minutes.
func (p *Preview) WaitReady(ctx context.Context) error {
	logf(p.log, "waiting until every job shows its planned state")
	deadline := time.Now().Add(2 * time.Minute)
	titles := titlesOf(p.jobs)
	for {
		rows, err := snapshotRows(p.conn, p.created)
		if err != nil {
			return err
		}
		gaps := readyGaps(p.jobs, titles, p.created, rows)
		if len(gaps) == 0 {
			logf(p.log, "ready after %s", time.Since(p.started).Round(time.Second))
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("preview: %d of %d jobs are not as planned: %s",
				len(gaps), len(p.created), strings.Join(gaps, "; "))
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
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
