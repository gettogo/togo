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
	// read and is left out.
	want := "m/main/main-1 m/main/main-2 c/main/k4 m/k4/k4-1 m/k4/k4-2 c/main/k5 m/k5/k5-1 m/k5/k5-2"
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
