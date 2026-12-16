package kimi

import (
	"testing"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/adapters/internal/evidence"
)

// Evidence cases (testdata/evidence/cases.json) describe how a send that
// left the helper may or may not show up in Kimi Code's wire log. Kimi
// records no entry ids, so prompt claim marks and sealed windows are
// record-line offsets there (shared runner: 1-based lines). Approval
// requests are the interaction id the mapper keys its question item by;
// a resolved record fills that item with the decision, and an item the
// turn closed around without an answer counts as never answered.
func TestEvidenceCases(t *testing.T) {
	cases, err := evidence.Load("testdata/evidence")
	if err != nil {
		t.Fatal(err)
	}
	if len(cases) != 7 {
		t.Fatalf("%d cases, want 3 prompt cases and 4 approval cases", len(cases))
	}
	r := &evidence.Runner{
		Dir:     "testdata/evidence",
		New:     func(string) harness.Mapper { return NewWire(harness.Env{Cwd: "/Users/user/proj"}) },
		Records: evidence.LineRecords,
		RecordID: func(raw string) string {
			if id := evidence.FieldID("promptId", raw); id != "" {
				return id
			}
			return evidence.FieldID("id", raw)
		},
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
