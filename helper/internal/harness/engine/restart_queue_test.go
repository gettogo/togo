package engine

import (
	"context"
	"errors"
	"github.com/gettogo/togo/helper/internal/session"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/spec"
)

// Name a conversation with a mapper record, as the new endpoint's
// first thread/resume or session record does.
func nameChat(s *sess, name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.recordLocked("fake.events", harness.Record{Source: "events", Data: []byte(`{"state":{"conversation":"` + name + `"}}`)})
}

func TestQueuedAcrossEndpointChange(t *testing.T) {
	for _, tc := range []struct {
		name, id string
		count    int
	}{
		{"one", "s_queueep001", 1},
		{"several", "s_queueep002", 3},
		{"cancel", "s_queueep003", 3},
		{"move", "s_queueep004", 2},
		{"silent", "s_queueep006", 1},
		{"handoff", "s_queueep007", 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			var status atomic.Value
			status.Store("working")
			p := &seqPane{}
			e := statusEngine(t, tc.id, p, &status)
			old, err := e.served(ctx, tc.id)
			if err != nil {
				t.Fatal(err)
			}
			nameChat(old, "original")
			texts := []string{"first", "second", "third"}[:tc.count]
			var ids []string
			for _, text := range texts {
				ids = append(ids, queue(t, e, tc.id, text))
			}
			cancel := func(i int) {
				t.Helper()
				res, err := e.Act(ctx, harness.ActionRequest{Session: tc.id, Action: harness.ActionStop, Target: ids[i]})
				if err != nil || res.Result != harness.ResultApplied {
					t.Fatalf("cancel %d: %v %v", i, res, err)
				}
			}
			unlock := LockTyping(tc.id)
			defer func() {
				if unlock != nil {
					unlock()
				}
			}()
			status.Store("idle")
			// The old drain can be waiting for the same writer.
			time.Sleep(2 * e.scaled(idleSettle))
			want := tc.count
			if tc.name == "cancel" {
				want--
				cancel(0)
			}
			e.restart(tc.id)
			next, err := e.served(ctx, tc.id)
			if err != nil {
				t.Fatal(err)
			}
			if n := next.queueLen(); n != want {
				t.Fatalf("replacement holds %d of %d queued prompts", n, len(ids))
			}
			unlock()
			unlock = nil
			if tc.name == "cancel" {
				cancel(2)
				texts = texts[1:2]
			}
			// A quiet new endpoint alone is not proof of which chat it shows.
			if e.typeNext(next) {
				t.Fatal("typed before the new chat was known")
			}
			if tc.name == "handoff" {
				removed, sent, err := e.takeBack(ctx, old, ids[0])
				if err != nil || !removed || sent {
					t.Fatalf("cancel across handoff = %v %v %v", removed, sent, err)
				}
				texts = texts[1:]
			}
			if tc.name == "silent" {
				next.checkCarriedQueue()
				it, _ := e.log.Get(tc.id, ids[0])
				if it.User == nil || it.User.Queued || !it.User.Withdrawn || next.queueLen() != 0 {
					t.Fatal("unconfirmed prompt not withdrawn")
				}
				return
			}
			if tc.name == "move" {
				nameChat(next, "other")
				items, _ := e.log.Before(tc.id, 1000, 50)
				for _, text := range texts {
					if !slices.ContainsFunc(items, func(it harness.Item) bool { return it.Notice != nil && strings.Contains(it.Notice.Text, text) }) {
						t.Errorf("no notice for %q", text)
					}
				}
				if next.queueLen() != 0 {
					t.Error("another chat inherited the queue")
				}
				if _, typed := p.snapshot(); len(typed) > 0 {
					t.Fatalf("typed %q", typed)
				}
				return
			}
			nameChat(next, "original")
			waitFor(t, func() bool { _, typed := p.snapshot(); return len(typed) >= len(texts) })
			if _, typed := p.snapshot(); !slices.Equal(typed, texts) || next.queueLen() != 0 || old.queueLen() != 0 {
				t.Fatalf("typed %q, want %q once", typed, texts)
			}
		})
	}
}

func TestFailedRespawnKeepsQueue(t *testing.T) {
	t.Parallel()
	const id = "s_queueep005"
	var status atomic.Value
	status.Store("working")
	p := &seqPane{}
	var e *Engine
	e = statusEngine(t, id, p, &status, func(c *Config) {
		c.Relaunch = func(context.Context, string, int, []string, session.Mark) error {
			e.restart(id) // EndpointArgs succeeded, then RespawnPane failed.
			return errors.New("respawn failed")
		}
	})
	s, err := e.served(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	nameChat(s, "original")
	queue(t, e, id, "waiting")
	status.Store("idle")
	res, err := e.runRelaunch(context.Background(), s, &spec.Relaunch{Argv: []string{"fake", "resume", "other"}}, nil)
	if err != nil || res.Result != harness.ResultFailed {
		t.Fatalf("relaunch: %v %v", res, err)
	}
	current, err := e.served(context.Background(), id)
	if err != nil || current != s {
		t.Fatal("failed relaunch detached the old chat and queue")
	}
	waitFor(t, func() bool { _, typed := p.snapshot(); return slices.Equal(typed, []string{"waiting"}) })
}
