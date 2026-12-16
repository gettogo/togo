package goose

import (
	"testing"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/adapters/internal/evidence"
)

// Evidence cases (testdata/evidence/cases.json) describe how a send that
// left the helper may or may not show up in Goose's sessions.db: the
// session and message rows replay in row order through the goose.db
// mapper, claim marks and proofs are message row ids, and approvals are
// native - the toolConfirmation part draws the confirm-<tool call id>
// question item and the hidden toolConfirmationResponse row settles it
// with the permission label, which is what became of the request the
// answer named.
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
		RecordID: func(raw string) string { return evidence.FieldID("message_id", raw) },
		Approval: func(items map[string]harness.Item, requestID string) (bool, string) {
			return evidence.AnswerOf(t, items, func(id string) bool { return id == "confirm-"+requestID })
		},
	}
	for _, c := range cases {
		t.Run(c.Name, func(t *testing.T) { evidence.Run(t, r, c) })
	}
}
