package store

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/wire/workspace"
)

// follower keeps the records a client would, keyed by kind and ID.
type follower struct {
	records map[string]workspace.Item
	cursor  string
}

func key(kind, id string) string { return kind + "/" + id }

func (f *follower) apply(items workspace.Items) {
	for _, it := range items {
		id := identity(it)
		f.records[key(id.Kind, id.ID)] = it
	}
}

// dangling lists references from records the follower holds to records it
// does not. Every reference a client acts on must resolve.
func (f *follower) dangling() []string {
	var out []string
	need := func(from, kind, id string) {
		if id != "" && f.records[key(kind, id)] == nil {
			out = append(out, from+" -> "+key(kind, id))
		}
	}
	for k, it := range f.records {
		switch v := it.(type) {
		case *workspace.Conversation:
			need(k, kindMessage, v.LatestMessageID)
			need(k, kindMessage, v.ReadThroughID)
			need(k, kindRun, v.ActiveRunID)
			need(k, kindDraft, v.ID)
		case *workspace.Message:
			need(k, kindConversation, v.ConversationID)
		case *workspace.Request:
			if v.State == "open" || v.State == "claimed" || v.State == "uncertain" {
				need(k, kindRun, v.RunID)
			}
		case *workspace.Receipt:
			if v.State == "accepted" {
				need(k, kindRequest, v.BlockingRequestID)
			}
			need(k, kindMessage, v.MessageID)
		}
	}
	return out
}

// A follower that lags behind a busy writer gets, at every step, a batch
// that takes it to the head with nothing it holds pointing at a record it
// lacks.
func TestALaggingFollowerAlwaysHoldsAConsistentState(t *testing.T) {
	s, _ := openTest(t)
	recovered(t, s)
	for _, c := range []string{"c1", "c2"} {
		seedConversation(t, s, c)
	}
	fl := &follower{records: map[string]workspace.Item{}}
	for page := (workspace.Page{}); ; {
		page = must[workspace.Page](t)(s.Snapshot(ctx, SnapshotRequest{Page: page.Next}))
		fl.apply(page.Items)
		fl.cursor = page.Cursor
		if page.Next == "" {
			break
		}
	}
	done := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	batches := 0
	go func() {
		defer wg.Done()
		rng := rand.New(rand.NewPCG(7, 7))
		for finished := false; !finished; {
			select {
			case <-done:
				finished = true
			default:
				time.Sleep(time.Duration(rng.IntN(20)) * time.Millisecond)
			}
			ev, err := s.Follow(ctx, FollowRequest{After: fl.cursor})
			if err != nil {
				t.Errorf("follow: %v", err)
				return
			}
			if ev == nil {
				continue
			}
			if ev.Previous != fl.cursor {
				t.Errorf("batch starts at %s, follower is at %s", ev.Previous, fl.cursor)
				return
			}
			fl.apply(ev.Put)
			fl.cursor = ev.Cursor
			batches++
			if d := fl.dangling(); len(d) > 0 {
				t.Errorf("after batch to %s: %s", ev.Cursor, strings.Join(d, ", "))
				return
			}
		}
	}()
	busyWriter(t, s, 300)
	close(done)
	wg.Wait()
	if head := must[string](t)(s.Head(ctx)); fl.cursor != head {
		t.Fatalf("follower ended at %s, head %s", fl.cursor, head)
	}
	t.Logf("%d batches", batches)
}

// busyWriter interleaves sends, runs, requests, answers, proof and reads
// over two conversations.
func busyWriter(t *testing.T, s *Store, n int) {
	feeds := map[string]*feed{"c1": newFeed(s, "c1"), "c2": newFeed(s, "c2")}
	rng := rand.New(rand.NewPCG(1, 2))
	for i := range n {
		c := []string{"c1", "c2"}[rng.IntN(2)]
		f := feeds[c]
		id := fmt.Sprintf("w%d", i)
		switch rng.IntN(6) {
		case 0, 1:
			r, _ := s.Accept(ctx, "phone", id, Send{ConversationID: c, Generation: "g1", Mode: "queue", Content: &Content{Text: id}})
			if r.MessageID != "" && rng.IntN(2) == 0 {
				s.Accept(ctx, "phone", "r"+id, Advance{ConversationID: c, Generation: "g1", MessageID: r.MessageID})
			}
		case 2:
			native := fmt.Sprintf("u%d", i)
			f.read(t, 1, Reading{Runs: []RunUpdate{{Native: native, Phase: "waiting", StartedAt: time1}},
				Requests: []RequestUpdate{{RunNative: native, Native: "q", Question: "Go?", ResponseMode: "live", State: "open",
					Action: actionFor(), Choices: choicesFor()}}})
		case 3:
			var run, native, q string
			s.read.QueryRow(`SELECT r.native, r.id, q.id FROM run r JOIN conversation v ON v.active_run = r.id
				JOIN request q ON q.run = r.id WHERE v.id = ?`, c).Scan(&native, &run, &q)
			if q != "" {
				var n int64
				s.read.QueryRow(`SELECT rev FROM request WHERE id = ?`, q).Scan(&n)
				s.Accept(ctx, "phone", id, Answer{ConversationID: c, Generation: "g1", RunID: run, RequestID: q, RequestRev: rev(n), ChoiceID: "once"})
				f.read(t, 10, Reading{Requests: []RequestUpdate{{RunNative: native, Native: "q", State: "answered", ChoiceID: "once", Position: f.pos + 3}},
					Runs: []RunUpdate{{Native: native, Phase: "completed", StartedAt: time1, EndedAt: time2}}})
			}
		case 4:
			for _, w := range must[[]Work](t)(s.Select(ctx, 2)) {
				if res, err := s.Claim(ctx, ClaimRequest{EffectID: w.EffectID, Mark: feeds[w.ConversationID].mark(), Correlation: w.Text + w.ChoiceID}); err == nil && res.Claimed {
					s.RecordDispatch(ctx, w.EffectID, Sent)
					g := feeds[w.ConversationID]
					g.read(t, 10, Reading{Evidence: []Evidence{{Correlation: w.Text, Position: g.pos + 5}},
						Messages: []SourceMessage{{Key: id, Author: "agent", State: "complete", Body: "reply " + id}}})
				}
			}
		case 5:
			f.read(t, 1, Reading{Messages: []SourceMessage{{Key: id, Author: "agent", State: "complete", Body: "note"}}})
		}
	}
}

func TestABatchOverTheFrameLimitAsksForASnapshot(t *testing.T) {
	s, _ := openTest(t)
	seedConversation(t, s, "c1")
	start := must[string](t)(s.Head(ctx))
	for i := range 20 {
		send(t, s, fmt.Sprintf("k%d", i), strings.Repeat("x", 1000))
	}
	if _, err := s.Follow(ctx, FollowRequest{After: start, MaxBytes: 4 << 10}); !errors.Is(err, ErrBatchTooLarge) {
		t.Fatalf("got %v, want ErrBatchTooLarge", err)
	}
	ev := must[*Event](t)(s.Follow(ctx, FollowRequest{After: start, MaxBytes: 1 << 20}))
	if ev.Cursor != must[string](t)(s.Head(ctx)) {
		t.Fatal("a batch stopped short of the head")
	}
	if ev2 := must[*Event](t)(s.Follow(ctx, FollowRequest{After: ev.Cursor})); ev2 != nil {
		t.Fatalf("a follower at the head got %+v", ev2)
	}
}
