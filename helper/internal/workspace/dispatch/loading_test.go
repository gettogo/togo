package dispatch

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gettogo/togo/helper/internal/workspace/store"
	"github.com/gettogo/togo/helper/internal/workspace/terminal"
)

// Before the loader shows the conversation, Bind has no live process to
// offer. The stored session can only be used to give the reader priority.
type loadingBinder struct {
	*testRoster
	requests []string
	serve    func()
	full     bool
}

func (b *loadingBinder) Bind(ctx context.Context, id string) (Binding, error) {
	row, err := b.testRoster.Bind(ctx, id)
	if err != nil {
		return Binding{}, terminal.ErrUnknown
	}
	return row, nil
}

func (b *loadingBinder) prioritize(_ context.Context, id string) bool {
	b.requests = append(b.requests, id)
	if b.full {
		b.full = false
		return false
	}
	if b.serve != nil {
		b.serve()
	}
	return true
}

func TestLateStopRequestsTheWaitingConversation(t *testing.T) {
	for _, tc := range []string{"running", "full", "unserved", "replaced", "cancelled"} {
		t.Run(tc, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				b := &loadingBinder{testRoster: &testRoster{}}
				b.set(Binding{})
				s := &Service{ctx: t.Context(), boot: time.Now(), bind: b, roster: b}
				time.Sleep(5 * time.Second)
				row := Binding{Binding: terminal.Binding{
					ConversationID: "chat", SessionID: "target", Agent: "pi",
					Generation: "original", Availability: "online",
					Incarnation: terminal.Incarnation{PID: 1, Started: time.Now()},
				}}
				wait := 250 * time.Millisecond
				requests := 1
				switch tc {
				case "running", "replaced", "full":
					if tc == "full" {
						b.full = true
						requests = 2
						wait += 100 * time.Millisecond
					}
					if tc == "replaced" {
						row.Generation = "replacement"
					}
					b.serve = func() { time.AfterFunc(250*time.Millisecond, func() { b.set(row) }) }
				case "unserved":
					wait = 3 * time.Second
				case "cancelled":
					time.AfterFunc(wait, cancel)
				}
				start := time.Now()
				got, ok := s.stopBinding(ctx, store.Stop{ConversationID: "chat", Generation: "original"})
				if ok != (tc == "running" || tc == "full") || ok && got.SessionID != "target" {
					t.Fatalf("bound %t to %q", ok, got.SessionID)
				}
				if len(b.requests) != requests || b.requests[0] != "chat" || time.Since(start) != wait {
					t.Fatalf("bound %t after %v, priority requests %v", ok, time.Since(start), b.requests)
				}
			})
		})
	}
}
