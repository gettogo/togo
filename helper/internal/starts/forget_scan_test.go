package starts

import "testing"

// A Forget before the first listing: the id dropped after a later listing
// missed it stays dead to a read from before, as after any other Forget.
func TestAForgetBeforeTheFirstListingKeepsTheIDDead(t *testing.T) {
	r := New()
	r.Observe("s", 1)
	r.Forget("s")
	r.Gone("s", r.Mark())
	if r.Observe("s", 1) == Current {
		t.Error("a read from before the Forget brought the dropped id back")
	}
}
