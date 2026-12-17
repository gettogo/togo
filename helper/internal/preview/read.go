package preview

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/gettogo/togo/helper/internal/wire"
)

// rowState is what the workspace snapshot shows of one seated session:
// how many messages, the phases of its runs and how many open requests.
type rowState struct {
	msgs   int
	phases map[string]int
	asks   int
}

// snapshotRows reads the whole snapshot page by page over cl and sums up,
// per wanted session id, what a window would show. Messages, runs and
// requests hang off conversation ids, so conversation items give the
// mapping first.
func snapshotRows(cl *client, wanted []string) (map[string]*rowState, error) {
	rows := map[string]*rowState{}
	for _, id := range wanted {
		rows[id] = &rowState{phases: map[string]int{}}
	}
	convOf := map[string]string{} // conversation id -> session id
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
	type rec struct {
		Kind           string `json:"kind"`
		ID             string `json:"id"`
		SessionID      string `json:"sessionId"`
		ConversationID string `json:"conversationId"`
		Phase          string `json:"phase"`
		State          string `json:"state"`
	}
	recs := make([]rec, 0, len(items))
	for _, raw := range items {
		var r rec
		if json.Unmarshal(raw, &r) == nil {
			recs = append(recs, r)
		}
	}
	for _, r := range recs {
		if _, mine := rows[r.SessionID]; mine && r.Kind == "conversation" {
			convOf[r.ID] = r.SessionID
		}
	}
	for _, r := range recs {
		row := rows[convOf[r.ConversationID]]
		if row == nil {
			continue
		}
		switch r.Kind {
		case "message":
			row.msgs++
		case "run":
			row.phases[r.Phase]++
		case "request":
			if r.State == "open" {
				row.asks++
			}
		}
	}
	return rows, nil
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
		case row == nil || row.msgs == 0:
			gaps = append(gaps, name+" has no messages")
		case job.Special == "question" && row.asks != 1:
			gaps = append(gaps, fmt.Sprintf("%s has %d open questions, not its one", name, row.asks))
		case job.Special != "question" && row.asks != 0:
			gaps = append(gaps, name+" has an open question it was not planned with")
		case endPhase(job.Special) != "" && row.phases[endPhase(job.Special)] == 0:
			gaps = append(gaps, fmt.Sprintf("%s has no %s run yet", name, endPhase(job.Special)))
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
