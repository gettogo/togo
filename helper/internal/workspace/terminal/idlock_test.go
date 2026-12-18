package terminal

import (
	"context"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/starts"
)

// The worker never waits for an id held in the registry: whoever holds it
// may be ending a start and waiting, through the pane, on the worker. It
// reads which start is current and goes on.
func TestTheWorkerDoesNotWaitForTheIDsLock(t *testing.T) {
	reg := starts.New()
	r := newRig(t, t.TempDir(), Options{Starts: reg, Tick: 30 * time.Millisecond})
	defer r.close()
	r.session("s1", "codex", "/w", 4)
	info := r.started("s1", 1)
	hold, held := make(chan struct{}), make(chan struct{})
	go reg.Under("s1", 1, func(starts.Verdict) { close(held); <-hold })
	<-held
	defer close(hold)

	r.term.SessionChanged(info)
	ran := make(chan struct{})
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := r.term.ask(ctx, func() { close(ran) }); err != nil {
		t.Fatalf("the worker waited for the id: %v", err)
	}
	select {
	case <-ran:
	case <-ctx.Done():
		t.Fatal("the worker waited for the id")
	}
}
