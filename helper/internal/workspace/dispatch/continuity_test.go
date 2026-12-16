package dispatch

import (
	"context"
	"crypto/rand"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/workspace/store"
)

type testQueueTokens struct {
	muTokens sync.Mutex
	tokens   map[string]string
}

func (q *testQueueTokens) QueueToken(_ context.Context, session string) (string, error) {
	q.muTokens.Lock()
	defer q.muTokens.Unlock()
	if q.tokens == nil {
		q.tokens = make(map[string]string)
	}
	if q.tokens[session] == "" {
		q.tokens[session] = rand.Text()
	}
	return q.tokens[session], nil
}

func (q *testQueueTokens) RetireQueue(_ context.Context, session string) error {
	q.muTokens.Lock()
	defer q.muTokens.Unlock()
	delete(q.tokens, session)
	return nil
}

// While the live stamp cannot be retired, a new legacy write would
// make the previous queue indistinguishable from a continuous one.
type unavailableTokens struct {
	Binder
	blocked atomic.Bool
}

func (u *unavailableTokens) RetireQueue(ctx context.Context, id string) error {
	if u.blocked.Load() {
		return ErrUnavailable
	}
	return u.Binder.RetireQueue(ctx, id)
}

func TestLostStoreRetiresTheStampBeforeHandback(t *testing.T) {
	ctx := t.Context()
	r := newRig(t, false, nil)
	tokens := &unavailableTokens{Binder: r.bind}
	tokens.blocked.Store(true)
	r.lane.bind = tokens
	r.lane.storageFailure(store.ErrUnavailable)
	req := harness.SendRequest{Session: r.ID, Text: "legacy", Mode: "now"}
	if _, err := r.Engine.Send(ctx, req); err == nil || len(r.Term.Submitted()) != 0 {
		t.Fatal("input returned to legacy before retiring the stamp", err)
	}
	tokens.blocked.Store(false)
	for deadline := time.Now().Add(5 * time.Second); r.lane.target.Current(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("input did not return to legacy")
		}
	}
	if stamp, err := tokens.QueueToken(ctx, r.ID); err != nil || stamp == r.lane.queueToken {
		t.Fatal("the previous queue still has authority", err)
	}
	if _, err := r.Engine.Send(ctx, req); err != nil || !slices.Equal(r.Term.Submitted(), []string{"legacy"}) {
		t.Fatal("legacy input did not resume", err)
	}
}
