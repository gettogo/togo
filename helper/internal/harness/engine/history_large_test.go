package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// bigMessages is a paged messages route whose messages are large, as a
// conversation with long tool outputs is: records are numbered from 1, the
// newest page is asked for with limit and order, an older one with the
// cursor the answer named, and the answer is as long as its page is.
type bigMessages struct {
	mu       sync.Mutex
	total    int
	size     int
	requests []string
}

func (b *bigMessages) record(n int) string {
	// An assistant message of 2.x (testdata/v2/messages.json) holding one
	// tool call with a long output.
	return fmt.Sprintf(`{"id":"msg_%04d","type":"assistant","time":{"created":%d},"content":[{"type":"tool","id":"call_%d","name":"bash","state":{"status":"completed","content":[{"type":"text","text":%q}]}}]}`,
		n, 1795000000000+int64(n), n, strings.Repeat("x", b.size))
}

func (b *bigMessages) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	b.mu.Lock()
	defer b.mu.Unlock()
	q := r.URL.Query()
	b.requests = append(b.requests, r.URL.RawQuery)
	limit, _ := strconv.Atoi(q.Get("limit"))
	end := b.total // records 1..end are older than the page asked for
	if c := q.Get("cursor"); c != "" {
		end, _ = strconv.Atoi(strings.TrimPrefix(c, "before"))
	}
	start := max(end-limit, 0)
	var page []string
	for n := end; n > start; n-- {
		page = append(page, b.record(n))
	}
	cursor := "null"
	if start > 0 {
		cursor = strconv.Quote("before" + strconv.Itoa(start))
	}
	w.Header().Set("Content-Type", "application/json")
	fmt.Fprintf(w, `{"data":[%s],"cursor":{"next":%s}}`, strings.Join(page, ","), cursor)
}

// 200 messages with 30 KB tool outputs are 6 MB: the first page of the
// route alone passes the 2 MiB a read may take. The read must not fail
// whole: it asks again for a smaller page, keeps reading older ones within
// its bounds, and says that earlier messages are not shown.
func TestAPagedAnswerOverTheReadCapIsAskedAgainForASmallerPage(t *testing.T) {
	route := &bigMessages{total: 400, size: 30 << 10}
	e, s := engineServing(t, route)
	h := pagedHistory(0)
	h.Path = "/log/{{.conversation}}?limit=200&order=desc"
	events, partial, err := e.readHistory(context.Background(), s, h, "A")
	if err != nil {
		t.Fatalf("the read failed whole: %v", err)
	}
	var newest, count int
	for _, raw := range events {
		var m struct{ ID string }
		_ = json.Unmarshal(raw, &m)
		if n, _ := strconv.Atoi(strings.TrimPrefix(m.ID, "msg_")); n > newest {
			newest = n
		}
		count++
	}
	if newest != 400 || count < 10 || count >= 400 || !partial {
		t.Errorf("read %d messages up to %d, partial %v: want the newest ones that fit, and partial", count, newest, partial)
	}
	route.mu.Lock()
	defer route.mu.Unlock()
	if len(route.requests) > 20 {
		t.Errorf("%d requests, want a bounded number: %q", len(route.requests), route.requests)
	}
}
