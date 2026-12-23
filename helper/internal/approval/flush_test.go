package approval

import (
	"context"
	"os"
	"testing"
	"testing/synctest"

	"github.com/gettogo/togo/helper/internal/detect"
	"github.com/gettogo/togo/helper/internal/panelock"
)

// heldTmux answers a capture only once gate is closed.
type heldTmux struct {
	*fakeTmux
	gate chan struct{}
}

func (h heldTmux) CapturePane(ctx context.Context, target string) (string, error) {
	<-h.gate
	return h.fakeTmux.CapturePane(ctx, target)
}

// After a restart each kept approval is checked against its pane in the
// background. Flush waits for that check and for what it writes, so
// nothing is written once it returned.
func TestFlushWaitsForTheChecksOfRestoredApprovals(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const id = "s_flushcheck"
		defer panelock.Forget(id) // its lock belongs to this bubble
		path := keptPath(t)
		st := New(Config{Tmux: &fakeTmux{screen: menu}, Pub: &fakePub{}, Path: path})
		p, _ := detect.Detect(menu)
		st.PromptSeen(context.Background(), id, p)
		st.Flush()
		if _, err := os.Stat(path); err != nil {
			t.Fatal(err)
		}

		// The prompt was answered at the desk while the helper was down.
		tm := heldTmux{fakeTmux: &fakeTmux{screen: "$ "}, gate: make(chan struct{})}
		st = New(Config{Tmux: tm, Pub: &fakePub{}, Path: path})
		flushed := make(chan struct{})
		go func() {
			st.Flush()
			close(flushed)
		}()
		synctest.Wait()
		select {
		case <-flushed:
			t.Error("Flush returned while a restored approval was still being checked")
		default:
		}
		close(tm.gate)
		<-flushed
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Errorf("the closed approval is still kept after Flush: %v", err)
		}
		synctest.Wait()
	})
}
