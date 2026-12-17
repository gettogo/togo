package starts

import (
	"sync"
	"testing"
)

// Failed and Gone of one start at once: both write the id's state, so
// both hold its lock (run with -race).
func TestFailedAndGoneTakeTheIDsLock(t *testing.T) {
	for i := 0; i < 300; i++ {
		r := New()
		r.Begin("s", 1)
		mark := r.Mark()
		var w sync.WaitGroup
		w.Add(2)
		go func() { defer w.Done(); r.Gone("s", mark) }()
		go func() { defer w.Done(); r.Failed("s", 1) }()
		w.Wait()
	}
}
