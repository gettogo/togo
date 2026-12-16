package store

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/wire/workspace"
)

// TestTimingsAtRealSize fills a store with 200 conversations, one of them
// with 20,000 messages, every body 64 KiB, and times a first snapshot
// page, one accept and one proof. It writes about 1.6 GB, so it runs only
// with TOGO_STORE_SCALE=1.
func TestTimingsAtRealSize(t *testing.T) {
	if os.Getenv("TOGO_STORE_SCALE") == "" {
		t.Skip("set TOGO_STORE_SCALE=1")
	}
	s, _ := openTest(t)
	recovered(t, s)
	body := strings.Repeat("0123456789abcdef", 4<<10)
	start := time.Now()
	for c := range 200 {
		id := fmt.Sprintf("c%03d", c)
		seedConversation(t, s, id)
		count := 20
		if c == 0 {
			count = 20_000
		}
		f := newFeed(s, id)
		for from := 0; from < count; from += 500 {
			var msgs []SourceMessage
			for i := from; i < min(from+500, count); i++ {
				msgs = append(msgs, SourceMessage{Key: fmt.Sprintf("m%d", i), Author: "agent", State: "complete", Body: body,
					At: time.Unix(int64(i), 0)})
			}
			f.read(t, int64(len(msgs)), Reading{Messages: msgs})
		}
	}
	var size int64
	s.read.QueryRow(`SELECT page_count * page_size FROM pragma_page_count(), pragma_page_size()`).Scan(&size)
	t.Logf("filled %d MB in %s", size>>20, time.Since(start).Round(time.Second))

	median := func(name string, n int, fn func(i int) time.Duration) {
		var times []time.Duration
		for i := range n {
			times = append(times, fn(i))
		}
		slices.Sort(times)
		t.Logf("%s: median %s, slowest %s of %d", name, times[n/2].Round(time.Microsecond), times[n-1].Round(time.Microsecond), n)
	}
	median("first snapshot page", 9, func(int) time.Duration {
		t0 := time.Now()
		page := must[workspace.Page](t)(s.Snapshot(ctx, SnapshotRequest{}))
		if len(page.Items) == 0 {
			t.Fatalf("first page: %d items, next %q", len(page.Items), page.Next)
		}
		return time.Since(t0)
	})
	f := newFeed(s, "c000")
	f.pos = 20_000
	median("accept (64 KiB send, busy conversation)", 9, func(i int) time.Duration {
		t0 := time.Now()
		r := must[Receipt](t)(s.Accept(ctx, "phone", fmt.Sprintf("a%d", i), Send{ConversationID: "c000", Generation: "g1",
			Mode: "queue", Content: &Content{Text: body}}))
		if r.State != "accepted" {
			t.Fatalf("receipt %+v", r)
		}
		return time.Since(t0)
	})
	median("proof (a reading with a 64 KiB message that settles one claim)", 9, func(i int) time.Duration {
		work := must[[]Work](t)(s.Select(ctx, 1))
		text := work[0].Text[:16] + fmt.Sprint(i)
		claim(t, s, work[0].EffectID, f, text)
		t0 := time.Now()
		f.read(t, 10, Reading{Evidence: []Evidence{{Correlation: text, Position: f.pos + 5}},
			Messages: []SourceMessage{{Key: fmt.Sprintf("r%d", i), Author: "agent", State: "complete", Body: body}}})
		elapsed := time.Since(t0)
		if st := effectState(t, s, work[0].CommandID); st != "applied" {
			t.Fatalf("effect %s", st)
		}
		return elapsed
	})
}
