package crush

import (
	"testing"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/adapters/internal/evidence"
)

// Evidence cases (testdata/evidence/cases.json) describe how a send that
// left the helper may or may not show up in crush.db: session and
// message rows replay in row order through the crush.db mapper, claim
// marks and proofs are message row ids (the row line is the intake's
// first carrier), and a permission dialog leaves no row of its own -
// the answer survives only as the question tool call's result, whose
// Answered closure is what became of the request the answer named.
func TestEvidenceCases(t *testing.T) {
	cases, err := evidence.Load("testdata/evidence")
	if err != nil {
		t.Fatal(err)
	}
	if len(cases) != 7 {
		t.Fatalf("%d cases, want 3 prompt cases and 4 approval cases", len(cases))
	}
	r := &evidence.Runner{
		Dir:      "testdata/evidence",
		New:      func(string) harness.Mapper { return newDB(harness.Env{Cwd: "/Users/user/proj"}) },
		Records:  evidence.LineRecords,
		RecordID: func(raw string) string { return evidence.FieldID("id", raw) },
		Approval: func(items map[string]harness.Item, requestID string) (bool, string) {
			x, ok := items[requestID]
			if !ok || x.Question == nil {
				return false, ""
			}
			for _, v := range x.Question.Answered {
				if len(v) > 0 {
					return true, v[0]
				}
			}
			return false, ""
		},
	}
	for _, c := range cases {
		t.Run(c.Name, func(t *testing.T) { evidence.Run(t, r, c) })
	}
}
