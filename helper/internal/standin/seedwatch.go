package standin

import (
	"context"
	"time"

	"github.com/gettogo/togo/helper/internal/standin/ctl"
)

// watchSeed answers the e2e host's requests to write earlier turns into the
// conversation (ctl.RequestSeed): it looks for one every 50 ms until ctx
// ends. Without a Togo session id there is nothing to look for.
func watchSeed(ctx context.Context, home, session string, seed func(turns int) error) {
	if session == "" {
		return
	}
	tick := time.NewTicker(50 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			if n, ok := ctl.TakeSeed(home, session); ok {
				ctl.FinishSeed(home, session, seed(n))
			}
		}
	}
}
