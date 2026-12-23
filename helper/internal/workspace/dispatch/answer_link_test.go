package dispatch

import (
	"testing"

	"github.com/gettogo/togo/helper/internal/approval"
	"github.com/gettogo/togo/helper/internal/harness/engine"
	"github.com/gettogo/togo/helper/internal/wire"
)

func TestAnswerChecksThePhoneCopyEvenBeforeTheStoreCatchesUp(t *testing.T) {
	for _, tc := range []struct {
		name, before, stored, own, want string
	}{
		{"live first", "", "", "first", ""},
		{"both linked", "", "first", "first", ""},
		{"phone answered first", "", "", "taken", answeredElsewhere},
		{"store saw a different offer", "", "other", "first", requestChanged},
		{"no matching reservation", "", "other", "", requestChanged},
		{"lost link", "first", "", "first", requestChanged},
		{"replaced link", "first", "other", "other", requestChanged},
		{"live replacement", "first", "first", "other", requestChanged},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := &fakeApprovals{
				waiting: map[string]wire.Approval{"first": {RequestID: "first"}},
				ended:   map[string]approval.Ending{"taken": {Resolution: wire.ResolutionPhone}},
			}
			dst := target{linked: tc.before}
			if got := dst.checkLink(tc.stored, engine.Question{OfferLink: tc.own}, a); got != tc.want {
				t.Fatalf("reason %q, want %q", got, tc.want)
			}
			if tc.want == "" && dst.linked != "first" {
				t.Fatal("the answer would leave its phone copy open")
			}
		})
	}
}
