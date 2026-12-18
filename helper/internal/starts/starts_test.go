package starts

import (
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"
)

type ends struct {
	mu  sync.Mutex
	got []string
}

func (e *ends) end(id string, n int) {
	e.mu.Lock()
	e.got = append(e.got, fmt.Sprintf("%s:%d", id, n))
	e.mu.Unlock()
}

func (e *ends) list() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return slices.Clone(e.got)
}

func newRecorded() (*Registry, *ends) {
	r, e := New(), &ends{}
	r.Own(e.end)
	return r, e
}

// A restore begins start 2: start 1 ends before anything of 2 exists, a
// late word of start 1 is late, a removal of start 1 ends nothing, and a
// number is never used twice.
func TestBeginEndsTheEarlierStartOnce(t *testing.T) {
	r, e := newRecorded()
	if v := r.Observe("s", 1); v != Current {
		t.Fatalf("start 1: %v", v)
	}
	if !r.Begin("s", 2) {
		t.Fatal("begin 2 refused")
	}
	if got := e.list(); !slices.Equal(got, []string{"s:1"}) {
		t.Fatalf("ends %v, want start 1 once", got)
	}
	if v := r.Observe("s", 1); v != Dead {
		t.Fatalf("start 1 after begin 2: %v", v)
	}
	if r.End("s", 1) {
		t.Fatal("start 1 ended twice")
	}
	if r.Begin("s", 2) || r.Begin("s", 1) {
		t.Fatal("a number used again")
	}
	if n, live := r.Current("s"); n != 2 || !live {
		t.Fatalf("current %d %v", n, live)
	}
}

// A later start observed first replaces the earlier one; the earlier one
// is late from then on and a removal of it is not about the current one.
func TestALaterStartObservedReplacesTheEarlier(t *testing.T) {
	r, e := newRecorded()
	r.Observe("s", 1)
	r.Observe("s", 2)
	if v := r.Observe("s", 1); v != Dead {
		t.Fatalf("start 1: %v", v)
	}
	if got := e.list(); !slices.Equal(got, []string{"s:1"}) {
		t.Fatalf("ends %v", got)
	}
}

// The first start of an id seen after a helper restart ends nothing: what
// the owners hold of it may be its own, read back from disk.
func TestTheFirstStartSeenEndsNothing(t *testing.T) {
	r, e := newRecorded()
	if v := r.Observe("s", 4); v != Current {
		t.Fatalf("start 4: %v", v)
	}
	if got := e.list(); len(got) != 0 {
		t.Fatalf("ends %v, want none", got)
	}
}

// A start that died before it was published is dead, not current.
func TestAStartRemovedBeforeItWasSeenIsDead(t *testing.T) {
	r, _ := newRecorded()
	r.Observe("s", 1)
	r.End("s", 2)
	if v := r.Observe("s", 2); v != Dead {
		t.Fatalf("start 2: %v", v)
	}
}

// Begin(2), an empty scan during provisioning, the publish of 2: the next
// empty scan ends start 2, exactly once.
func TestAStartingStartOutlivesAnEmptyScan(t *testing.T) {
	r, e := newRecorded()
	r.Observe("s", 1)
	r.Begin("s", 2)
	mark := r.Mark()
	if _, ended, _ := r.Gone("s", mark); ended {
		t.Fatal("an empty scan during provisioning ended start 2")
	}
	r.Observe("s", 2) // published
	mark = r.Mark()
	n, ended, _ := r.Gone("s", mark)
	if !ended || n != 2 {
		t.Fatalf("the scan after the publish: %d %v", n, ended)
	}
	if _, again, _ := r.Gone("s", r.Mark()); again {
		t.Fatal("start 2 ended twice")
	}
	if got := e.list(); !slices.Equal(got, []string{"s:1", "s:2"}) {
		t.Fatalf("ends %v", got)
	}
}

// A listing begun before the start was confirmed cannot end it.
func TestAListingFromBeforeTheConfirmationEndsNothing(t *testing.T) {
	r, _ := newRecorded()
	mark := r.Mark()
	r.Begin("s", 1)
	r.Confirm("s", 1)
	if _, ended, _ := r.Gone("s", mark); ended {
		t.Fatal("a listing from before the start ended it")
	}
	if n, ended, _ := r.Gone("s", r.Mark()); !ended || n != 1 {
		t.Fatalf("a listing after it: %d %v", n, ended)
	}
}

// Forget ends the id. A look-up, or a listing begun before it, finds the
// start dead however late it comes; a listing begun after it that misses
// the id drops it, so the registry does not grow, and reads from before
// stay refused after that too.
func TestForgetDropsTheIDAfterAListingWithoutIt(t *testing.T) {
	r, e := newRecorded()
	r.Observe("s", 3)
	early := r.Mark() // a listing begun before the kill
	r.Forget("s")
	if got := e.list(); !slices.Equal(got, []string{"s:3"}) {
		t.Fatalf("ends %v", got)
	}
	if v := r.Listed("s", 3, early); v != Dead {
		t.Fatalf("the listing from before the kill found start 3 %v", v)
	}
	if v := r.Observe("s", 3); v != Dead {
		t.Fatalf("a look-up after the kill found start 3 %v", v)
	}
	if _, ended, _ := r.Gone("s", early); ended {
		t.Fatal("ended twice")
	}
	r.Gone("s", r.Mark())
	r.mu.Lock()
	n := len(r.ids)
	r.mu.Unlock()
	if n != 0 {
		t.Fatalf("%d ids kept", n)
	}
	if v := r.Listed("s", 3, early); v != Dead {
		t.Fatalf("the listing from before the kill, after the drop: %v", v)
	}
	if v := r.Observe("s", 3); v != Dead {
		t.Fatalf("a look-up after the drop: %v", v)
	}
}

// After Forget an id is taken again only on positive evidence: a listing
// begun after the Forget that shows it. Then it is current once more.
func TestAForgottenIDComesBackOnlyFromALaterListing(t *testing.T) {
	r, _ := newRecorded()
	r.Observe("s", 2)
	early := r.Mark()
	r.Forget("s")
	if v := r.Listed("s", 2, early); v != Dead {
		t.Fatalf("a listing from before: %v", v)
	}
	if v := r.Listed("s", 2, r.Mark()); v != Current {
		t.Fatalf("a listing from after that shows it: %v", v)
	}
	if n, live := r.Current("s"); n != 2 || !live {
		t.Fatalf("current %d %v", n, live)
	}
}

// Owners hear an end in the order they registered, and Under holds the
// id: a Begin waits for fn, and fn sees the verdict before it.
func TestOwnersInOrderAndUnderHoldsTheID(t *testing.T) {
	r := New()
	var order []string
	r.Own(func(string, int) { order = append(order, "first") })
	r.Own(func(string, int) { order = append(order, "second") })
	r.Observe("s", 1)
	in, out := make(chan struct{}), make(chan struct{})
	go r.Under("s", 1, func(v Verdict) {
		if v != Current {
			t.Errorf("under: %v", v)
		}
		close(in)
		<-out
	})
	<-in
	begun := make(chan struct{})
	go func() { r.Begin("s", 2); close(begun) }()
	select {
	case <-begun:
		t.Fatal("begin ran while the id was held")
	case <-time.After(30 * time.Millisecond):
	}
	close(out)
	<-begun
	if !slices.Equal(order, []string{"first", "second"}) {
		t.Fatalf("order %v", order)
	}
}

// An owner whose stop blocks does not hold up other ids.
func TestABlockedOwnerHoldsOnlyItsID(t *testing.T) {
	r := New()
	block := make(chan struct{})
	r.Own(func(id string, _ int) {
		if id == "slow" {
			<-block
		}
	})
	r.Observe("slow", 1)
	go r.End("slow", 1)
	done := make(chan struct{})
	go func() { r.Begin("other", 1); r.End("other", 1); r.Open(); close(done) }()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("another id waited for a blocked owner")
	}
	close(block)
}

// Preparing start 2 fails in a way that leaves open whether tmux made it.
// A listing begun after the failure decides: it shows the session, which
// is then current, or misses it, which ends it without announcing it.
// A listing begun before the failure decides nothing.
func TestAFailedStartIsDecidedByTheNextListing(t *testing.T) {
	for name, created := range map[string]bool{"created": true, "not created": false} {
		t.Run(name, func(t *testing.T) {
			r, e := newRecorded()
			r.Observe("s", 1)
			early := r.Mark()
			r.Begin("s", 2)
			r.Failed("s", 2)
			if _, ended, _ := r.Gone("s", early); ended {
				t.Fatal("a listing from before the failure ended start 2")
			}
			mark := r.Mark()
			if created {
				if v := r.Observe("s", 2); v != Current {
					t.Fatalf("start 2 listed: %v", v)
				}
				if _, ended, _ := r.Gone("s", mark); ended {
					t.Fatal("start 2 ended though listed")
				}
				return
			}
			n, ended, shown := r.Gone("s", mark)
			if !ended || n != 2 || shown {
				t.Fatalf("start 2 missed: %d ended %v shown %v; want ended, not shown", n, ended, shown)
			}
			if got := e.list(); !slices.Equal(got, []string{"s:1", "s:2"}) {
				t.Fatalf("ends %v", got)
			}
		})
	}
}
