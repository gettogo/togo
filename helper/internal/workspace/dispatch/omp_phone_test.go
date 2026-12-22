package dispatch

import (
	"testing"

	"github.com/gettogo/togo/helper/internal/harness"
)

// These tests answer OMP 19.8.4's forms as the phone does, over the same
// recorded sessions and screens as the workspace's.

func (r *ompRig) phone(t *testing.T, field string, picks ...string) harness.ActionResult {
	t.Helper()
	res, err := r.Act("answer", "ask-call_1", map[string]any{"answers": map[string]any{field: picks}})
	if err != nil {
		t.Fatal(err)
	}
	return res
}

// The desk left the required question out and stands on Submit, which says
// "1 flagged": the answer goes back to the question and is submitted.
func TestThePhoneAnswersAFlaggedOMPForm(t *testing.T) {
	r := oneOMP(t, "yes", "v19/ask-flagged")
	r.request(t, true)
	if res := r.phone(t, "ok", "No"); res.Result != harness.ResultApplied {
		t.Fatalf("%+v, keys %q", res, r.typed())
	}
	r.wantKeys(t, "BTab", "Down", "Space", "Tab", "BTab", "BTab", "Tab", "Enter")
}
