package dispatch

import (
	"slices"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/workspace/store"
)

// The reply is over in the agent's record, its receipt is still to be
// written and the chat has read none of it. A send at that moment waits at
// the gate for the receipt and then for the chat, and goes once.
func TestNowSendRightAfterAReplyWaitsForALaggingChat(t *testing.T) {
	for _, way := range []string{"phone", "workspace"} {
		t.Run(way, func(t *testing.T) {
			r, _, s, l, write := unprovenSend(t)
			release := r.holdRecords(t, `"one"`)
			early := make(chan []string, 1)
			go func() {
				// Past the gate and not yet typed: only now the chat reads.
				for {
					if _, err := r.db.ReadReceipt(t.Context(), "two"); err == nil || t.Context().Err() != nil {
						break
					}
					time.Sleep(5 * time.Millisecond)
				}
				time.Sleep(200 * time.Millisecond)
				early <- r.Term.Pasted()
				release[0]()
			}()
			write()
			began := time.Now()
			if second(t, s, l, way) {
				t.Fatal("refused after the reply ended")
			}
			r.waitStatus(t, "two", "applied")
			if took := time.Since(began); took > nowPatience+time.Second {
				t.Error("held for", took)
			}
			if got := <-early; !slices.Equal(got, []string{"one"}) {
				t.Error("typed before the chat had read the first turn", got)
			}
			if got := r.Term.Submitted(); !slices.Equal(got, []string{"one", "two"}) || r.enters() != 2 {
				t.Fatal(got)
			}
		})
	}
}

// A send that waited long at the gate does not start a full wait over.
func TestWaitAtTheGateCountsTowardsTheHold(t *testing.T) {
	for _, way := range []string{"phone", "workspace"} {
		t.Run(way, func(t *testing.T) {
			r, _, s, l, write := unprovenSend(t)
			r.holdRecords(t, `"one"`)
			time.AfterFunc(settlePatience*3/4, write)
			began := time.Now()
			if way == "phone" {
				if _, _, err := l.Submit(t.Context(), "owner", "two", "now", "two"); err == nil {
					t.Fatal("sent")
				}
			} else if second(t, s, l, way) {
				t.Fatal("refused at the gate")
			}
			for {
				if got, err := r.db.ReadReceipt(t.Context(), "two"); err == nil && got.State == "withdrawn" {
					break
				}
				if time.Since(began) > 30*time.Second {
					t.Fatal("never settled")
				}
				time.Sleep(10 * time.Millisecond)
			}
			took := time.Since(began)
			t.Logf("told after %v", took.Round(time.Millisecond))
			if took < settlePatience*3/4 || took > nowPatience+time.Second {
				t.Error("told after", took)
			}
			r.wantReceipt(t, "two", "withdrawn", store.TurnUnread)
			if got := r.Term.Pasted(); !slices.Equal(got, []string{"one"}) {
				t.Fatal(got)
			}
		})
	}
}
