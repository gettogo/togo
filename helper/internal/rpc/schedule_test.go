package rpc

import (
	"context"
	"encoding/json"
	"io"
	"sync"
	"testing"
	"testing/synctest"
)

// The stream can end while the first handler is finishing a commit. No
// waiting handler may skip ahead when its predecessor is cancelled.
func TestCancelledStreamReleasesAllSendTurns(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		info := HelperInfo{Optional: []Optional{{
			Methods:  []string{"send"},
			Schedule: func(string, json.RawMessage) (string, bool) { return "chat", false },
		}}}
		l := newOptionals(info).byMethod["send"]
		conn := newConn(io.Discard)
		ctx, cancel := context.WithCancel(withConn(t.Context(), conn))
		defer cancel()
		hold := make(chan struct{})
		entered := make(chan struct{}, 3)
		handler := goneHandler(func(context.Context, string) (any, *Error) {
			entered <- struct{}{}
			<-hold
			return true, nil
		})
		var running sync.WaitGroup
		for _, id := range []string{"1", "2", "3"} {
			if err := l.start(ctx, conn, &running, handler, request{Method: "send", ID: json.RawMessage(id)}); err != nil {
				t.Fatal(err)
			}
		}
		synctest.Wait()
		conn.close()
		cancel()
		synctest.Wait()
		close(hold)
		running.Wait()
		if len(entered) != 1 || len(l.tails) != 0 || len(l.slots) != 0 {
			t.Fatalf("ran %d handlers, retained %d turns and %d slots", len(entered), len(l.tails), len(l.slots))
		}
	})
}
