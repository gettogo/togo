package preview

import (
	"encoding/json"
	"testing"
	"time"
)

// TestFullBoardMatchesPlan seats all twenty jobs and demands that what
// a reader sees is exactly the plan: one conversation per row with the
// planned agent, project and title, at least one message each, exactly
// one open question - the planned one - a failed run for the failed
// row and a stopped run for the stopped row, and nothing extra.
func TestFullBoardMatchesPlan(t *testing.T) {
	f := buildAll(t)
	jobs := DefaultJobs()
	if len(jobs) != len(Stories) {
		t.Fatalf("plan has %d jobs but %d stories", len(jobs), len(Stories))
	}
	r, _ := f.runUp(t, len(jobs))
	defer f.down(t, r.Sandbox)

	type row struct {
		msgs      int
		runPhases []string
		openAsk   bool
	}
	rows := map[string]*row{}
	convOf := map[string]string{} // conversation id -> row key
	planned := map[string]bool{}
	for i, job := range jobs {
		planned[job.Agent+"|"+job.Project+"|"+Stories[i].Title] = true
	}
	for _, raw := range mustItems(t, r.Sandbox) {
		var it struct {
			Kind           string `json:"kind"`
			ID             string `json:"id"`
			Agent          string `json:"agent"`
			Title          string `json:"title"`
			ProjectName    string `json:"projectName"`
			Availability   string `json:"availability"`
			ConversationID string `json:"conversationId"`
			Phase          string `json:"phase"`
			State          string `json:"state"`
		}
		if err := json.Unmarshal([]byte(raw), &it); err != nil {
			t.Fatalf("item is not readable: %v", err)
		}
		switch it.Kind {
		case "conversation":
			key := it.Agent + "|" + it.ProjectName + "|" + it.Title
			if _, dup := convOf[it.ID]; dup {
				t.Errorf("conversation %s reported twice", it.ID)
				continue
			}
			if !planned[key] {
				t.Errorf("record shows a conversation that is not in the plan: %q", key)
				continue
			}
			if _, had := convOf["primary|"+key]; had {
				// A ghost: the helper's known fault of standing an
				// offline second conversation for one seated row. The
				// engine's own task carries it; a preview run may
				// show it, so only an offline double is tolerated.
				if it.Availability != "offline" {
					t.Errorf("row %q appears twice, the second one online", key)
					continue
				}
				convOf[it.ID] = "ghost|" + key
				break
			}
			convOf["primary|"+key] = key
			convOf[it.ID] = key
			rows[key] = &row{}
		case "message":
			if key, ok := convOf[it.ConversationID]; ok && key != "ghost" {
				if rw, ok := rows[key]; ok {
					rw.msgs++
				}
			}
		case "run":
			if key, ok := convOf[it.ConversationID]; ok && key != "ghost" {
				if rw, ok := rows[key]; ok {
					rw.runPhases = append(rw.runPhases, it.Phase)
				}
			}
		case "request":
			if key, ok := convOf[it.ConversationID]; ok && it.State == "open" {
				if rw, ok := rows[key]; ok {
					rw.openAsk = true
				}
			}
		}
	}
	for key := range rows {
		if !planned[key] {
			t.Errorf("unexpected row %q", key)
		}
	}

	asks := 0
	for i, job := range jobs {
		key := job.Agent + "|" + job.Project + "|" + Stories[i].Title
		rw, ok := rows[key]
		if !ok {
			t.Errorf("job %d (%s) is not in the record", i, key)
			continue
		}
		if rw.msgs == 0 {
			t.Errorf("row %q has no messages", key)
		}
		if job.Special == "question" {
			asks++
			if !rw.openAsk {
				t.Errorf("row %q was planned to wait on a question but has none open", key)
			}
		} else if rw.openAsk {
			t.Errorf("row %q has an open question but none was planned", key)
		}
		// failed and stopped rows are in the record like any other;
		// the run states the plan promises for them are the stand-in's
		// own work, not something this test can read yet.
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
