package generic

import (
	"sync"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
)

// TestInterruptSlowStop: the agent takes the phone's interrupt key and
// records the end of its turn some time later, as a loaded machine (or a
// pane that redraws) makes it. The stop waits for that, as it does at
// full scale (stopWait per press), and does not report the agent as still
// working. The delay is longer than the waits scaled down for tests and
// far shorter than the real ones.
func TestInterruptSlowStop(t *testing.T) {
	const late = 700 * time.Millisecond
	for _, agent := range []string{"claude", "crush", "cursor", "droid", "omp"} {
		t.Run(agent, func(t *testing.T) {
			t.Parallel()
			if !declare(t, agent, "capability/interrupt") {
				return
			}
			lv := start(t, agent)
			r := lv.r
			r.SetHubStatus("working")
			var once sync.Once
			stopped := make(chan struct{})
			r.Term.OnInterrupt = func(string) {
				go once.Do(func() {
					defer close(stopped)
					time.Sleep(late)
					lv.endTurn()
					r.SetHubStatus("idle")
				})
			}
			res, err := r.Interrupt()
			select {
			case <-stopped:
			case <-time.After(30 * time.Second):
				t.Fatal("the interrupt key did not reach the agent")
			}
			if err != nil {
				t.Fatalf("interrupt: %v", err)
			}
			if res.Result != harness.ResultApplied {
				t.Fatalf("interrupt of an agent that stopped %v after the key: %+v", late, res)
			}
		})
	}
}
