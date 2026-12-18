package terminal

import (
	"testing"

	"github.com/gettogo/togo/helper/internal/workspace/store"
)

// A request is fenced by its id and the occurrence it was asked under: a
// later process may number its asks afresh, and a new question that
// reuses an id of the earlier start is its own. Without an occurrence,
// the run it was asked on decides.
func TestARequestIsFencedByItsIDAndOccurrence(t *testing.T) {
	f := newFence()
	f.addRequest("7", "o1", "turn-a", owner{"s1", 1})
	f.addRequest("8", "", "turn-b", owner{"s1", 1})
	if !f.has(store.RequestUpdate{Native: "7", Occurrence: "o1", RunNative: "turn-c"}) {
		t.Fatal("the earlier start's ask is not fenced")
	}
	if f.has(store.RequestUpdate{Native: "7", Occurrence: "o2", RunNative: "turn-c"}) {
		t.Fatal("a new ask that reuses the id was fenced")
	}
	if !f.has(store.RequestUpdate{Native: "8", RunNative: "turn-b"}) || f.has(store.RequestUpdate{Native: "8", RunNative: "turn-c"}) {
		t.Fatal("an ask without occurrence goes by its run")
	}
	if o, ok := f.ownerOf(store.RequestUpdate{Native: "7", Occurrence: "o1"}); !ok || o != (owner{"s1", 1}) {
		t.Fatalf("owner %+v %v", o, ok)
	}
}
