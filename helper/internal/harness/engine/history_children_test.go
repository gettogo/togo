package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/gettogo/togo/helper/internal/harness/spec"
)

// A conversation's child conversations are read after its own past: for
// each, a record that names it and then its messages, as records of the same
// kind (#160). Only the newest children are read, one bounded page of each,
// and a child that cannot be read is left out.
func TestChildConversationsAreReadAfterTheMainPast(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	var requests []string
	srv := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		requests = append(requests, r.URL.RequestURI())
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/"); {
		case parts[0] == "kids" && parts[1] == "main":
			// Newest first, as a route may list them: five children.
			fmt.Fprint(w, `{"data":[{"id":"k5","t":5},{"id":"k4","t":4},{"id":"gone","t":3},{"id":"k2","t":2},{"id":"k1","t":1}]}`)
		case parts[0] == "log" && parts[1] == "gone":
			http.NotFound(w, r)
		case parts[0] == "log":
			fmt.Fprintf(w, `{"data":[{"n":"%s-2"},{"n":"%s-1"}],"cursor":{"next":null}}`, parts[1], parts[1])
		}
	})
	e, s := engineServing(t, srv)
	h := &spec.History{Path: "/log/{{.conversation}}?limit=200&order=desc", Items: ".data | reverse", As: "m",
		Page:     &spec.HistoryPage{Cursor: ".cursor.next", Param: "cursor", Omit: []string{"order"}},
		Children: &spec.HistoryChildren{Path: "/kids/{{.conversation}}", Items: ".data | sort_by(.t)", ID: ".id", As: "c", Max: 3}}
	events, partial, err := e.readHistory(context.Background(), s, h, "main")
	if err != nil || partial {
		t.Fatalf("read: partial %v, %v", partial, err)
	}
	// The main conversation's read does not wait for the children's.
	mu.Lock()
	for _, r := range requests {
		if strings.Contains(r, "/kids/") || strings.Contains(r, "/log/k") {
			t.Errorf("the main read asked for %s", r)
		}
	}
	mu.Unlock()
	events = append(events, e.readChildren(context.Background(), s, h, "main")...)
	var got []string
	for _, raw := range events {
		var rec struct {
			Type, Conversation string
			Data               map[string]any
		}
		_ = json.Unmarshal(raw, &rec)
		id := rec.Data["id"]
		if id == nil {
			id = rec.Data["n"]
		}
		got = append(got, fmt.Sprintf("%s/%s/%v", rec.Type, rec.Conversation, id))
	}
	// Max is 3: the newest three, gone, k4 and k5, oldest first. Gone cannot be
	// read and has its record only.
	// Each child's record comes again after its messages, which tell the
	// mapper they are all in; the one that cannot be read has the record alone.
	want := "m/main/main-1 m/main/main-2 c/main/gone c/main/k4 m/k4/k4-1 m/k4/k4-2 c/main/k4 c/main/k5 m/k5/k5-1 m/k5/k5-2 c/main/k5"
	if strings.Join(got, " ") != want {
		t.Errorf("records:\n%s\nwant:\n%s", strings.Join(got, " "), want)
	}
	mu.Lock()
	defer mu.Unlock()
	for _, r := range requests {
		if strings.Contains(r, "/log/k") && (!strings.Contains(r, "limit=50") || strings.Contains(r, "cursor")) {
			t.Errorf("a child's messages were asked for as %s, want one page of at most 50", r)
		}
	}
}

// The children together may bring only so many bytes and records of
// messages, whatever their number, and the newest are the ones read: the
// rest are listed with no messages, so their agent rows are still there.
func TestChildConversationsAreReadWithinABudget(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	messages := 0
	srv := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
		w.Header().Set("Content-Type", "application/json")
		if parts[0] == "kids" {
			var ks []string
			for i := 0; i < 40; i++ {
				ks = append(ks, fmt.Sprintf(`{"id":"k%02d","t":%d}`, i, i))
			}
			fmt.Fprintf(w, `{"data":[%s]}`, strings.Join(ks, ","))
			return
		}
		mu.Lock()
		messages++
		mu.Unlock()
		var ms []string
		for i := 0; i < 50; i++ {
			ms = append(ms, fmt.Sprintf(`{"n":"%s-%d","x":%q}`, parts[1], i, strings.Repeat("y", 2<<10)))
		}
		fmt.Fprintf(w, `{"data":[%s],"cursor":{"next":null}}`, strings.Join(ms, ","))
	})
	e, s := engineServing(t, srv)
	h := &spec.History{Path: "/log/{{.conversation}}?limit=200&order=desc", Items: ".data | reverse", As: "m",
		Page:     &spec.HistoryPage{Cursor: ".cursor.next", Param: "cursor", Omit: []string{"order"}},
		Children: &spec.HistoryChildren{Path: "/kids/{{.conversation}}", Items: ".data | sort_by(.t)", ID: ".id", As: "c"}}
	events := e.readChildren(context.Background(), s, h, "main")
	bytes, records, withMessages := 0, 0, map[string]bool{}
	listed := map[string]bool{}
	for _, raw := range events {
		var rec struct{ Type, Conversation string }
		_ = json.Unmarshal(raw, &rec)
		if rec.Type == "m" {
			bytes += len(raw)
			records++
			withMessages[rec.Conversation] = true
		} else {
			var c struct{ Data struct{ ID string } }
			_ = json.Unmarshal(raw, &c)
			listed[c.Data.ID] = true
		}
	}
	if bytes > historyChildBytes || records > historyChildEvents {
		t.Errorf("%d bytes and %d records of messages kept, budgets %d and %d", bytes, records, historyChildBytes, historyChildEvents)
	}
	if len(listed) != historyChildren || !listed["k39"] || !listed["k20"] || listed["k19"] {
		t.Errorf("%d children listed: %v", len(listed), listed)
	}
	if len(withMessages) == 0 || len(withMessages) >= historyChildren || !withMessages["k39"] || withMessages["k20"] {
		t.Errorf("children with messages: %v, want the newest only", withMessages)
	}
	// The same server gives the same answer.
	again := e.readChildren(context.Background(), s, h, "main")
	if len(again) != len(events) {
		t.Errorf("a second read gave %d records, the first %d", len(again), len(events))
	}
}
