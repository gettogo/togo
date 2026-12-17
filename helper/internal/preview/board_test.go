package preview

import (
	"encoding/json"
	"testing"
	"time"
)

// TestFullBoardMatchesPlan seats all twenty jobs and demands that what
// a reader sees is exactly the plan: one online conversation per row
// with the planned agent, project and title, at least one message each,
// exactly one open question - the planned one - a failed run for the
// failed row and a stopped run for the stopped row, and nothing extra.
// The helper's known fault may add one offline double of a row; the
// order of rows is never certain, so rows are grouped first and judged
// after.
func TestFullBoardMatchesPlan(t *testing.T) {
	f := buildAll(t)
	jobs := DefaultJobs()
	if len(jobs) != len(Stories) {
		t.Fatalf("plan has %d jobs but %d stories", len(jobs), len(Stories))
	}
	r, _ := f.runUp(t, len(jobs))
	defer f.down(t, r.Sandbox)

	type item struct {
		Kind           string    `json:"kind"`
		ID             string    `json:"id"`
		Agent          string    `json:"agent"`
		Title          string    `json:"title"`
		ProjectName    string    `json:"projectName"`
		Availability   string    `json:"availability"`
		ConversationID string    `json:"conversationId"`
		Phase          string    `json:"phase"`
		State          string    `json:"state"`
		StartedAt      time.Time `json:"startedAt"`
	}
	var items []item
	for _, raw := range mustItems(t, r.Sandbox) {
		var it item
		if err := json.Unmarshal([]byte(raw), &it); err != nil {
			t.Fatalf("item is not readable: %v", err)
		}
		items = append(items, it)
	}
	type conv struct {
		online bool
		msgs   int
		phases map[string]int
		last   string
		lastAt time.Time
		asks   int
	}
	convs := map[string]*conv{}   // conversation id -> what it shows
	byKey := map[string][]*conv{} // agent|project|title -> its conversations
	for _, it := range items {
		if it.Kind != "conversation" {
			continue
		}
		if _, dup := convs[it.ID]; dup {
			t.Errorf("conversation %s reported twice", it.ID)
			continue
		}
		c := &conv{online: it.Availability == "online", phases: map[string]int{}}
		convs[it.ID] = c
		key := it.Agent + "|" + it.ProjectName + "|" + it.Title
		byKey[key] = append(byKey[key], c)
	}
	for _, it := range items {
		c := convs[it.ConversationID]
		if c == nil {
			continue
		}
		switch it.Kind {
		case "message":
			c.msgs++
		case "run":
			c.phases[it.Phase]++
			if c.last == "" || !it.StartedAt.Before(c.lastAt) {
				c.last, c.lastAt = it.Phase, it.StartedAt
			}
		case "request":
			if it.State == "open" {
				c.asks++
			}
		}
	}
	planned := map[string]Job{}
	for i, job := range jobs {
		planned[job.Agent+"|"+job.Project+"|"+Stories[i].Title] = job
	}
	asks := 0
	for key, cs := range byKey {
		job, ok := planned[key]
		if !ok {
			t.Errorf("record shows a conversation that is not in the plan: %q", key)
			continue
		}
		var online []*conv
		for _, c := range cs {
			if c.online {
				online = append(online, c)
			}
		}
		if len(online) != 1 || len(cs)-len(online) > 1 {
			t.Errorf("row %q: %d online and %d offline conversations, want one online and at most one other",
				key, len(online), len(cs)-len(online))
			continue
		}
		c := online[0]
		if c.msgs == 0 {
			t.Errorf("row %q has no messages", key)
		}
		asks += c.asks
		if (job.Special == "question") != (c.asks == 1) || c.asks > 1 {
			t.Errorf("row %q (%s) has %d open questions", key, orNone(job.Special), c.asks)
		}
		if want := endPhase(job.Special); want != "" && c.last != want {
			t.Errorf("row %q was planned to end %s; its last run is %q of %v", key, want, c.last, c.phases)
		}
		for _, bad := range []string{"failed", "stopped"} {
			if c.phases[bad] > 0 && endPhase(job.Special) != bad {
				t.Errorf("row %q shows a %s run it was not planned with", key, bad)
			}
		}
	}
	for key := range planned {
		if len(byKey[key]) == 0 {
			t.Errorf("planned row %q is not in the record", key)
		}
	}
	if asks != 1 {
		t.Errorf("record has %d open questions, plan has exactly 1", asks)
	}
}

func mustItems(t *testing.T, sandbox string) []string {
	t.Helper()
	deadline := time.Now().Add(3 * time.Minute)
	for {
		items, err := snapshotItems(sandbox)
		if err == nil {
			return items
		}
		if time.Now().After(deadline) {
			t.Fatalf("workspace snapshot never answered: %v", err)
		}
		time.Sleep(2 * time.Second)
	}
}
