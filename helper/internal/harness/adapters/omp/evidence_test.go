package omp

import (
	"testing"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/adapters/internal/evidence"
)

// Evidence cases (testdata/evidence/cases.json) describe how a send that
// left the helper may or may not show up in omp's session JSONL: the
// session mapper replays the file line by line, every record carries its
// own short id, a prompt is proven by the user record carrying the text,
// and an approval by the ask tool's result record - its details name the
// request by tool call id and record which option was selected, so the
// answer is observable (a cancelled dialog records none, and the request
// stays unanswered until the turn ends). Claim marks, proofs and sealing
// records are those record ids; a window seals with a later user record.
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
		New:      func(string) harness.Mapper { return newSession(env()) },
		Records:  evidence.LineRecords,
		RecordID: func(raw string) string { return evidence.FieldID("id", raw) },
		Approval: func(items map[string]harness.Item, requestID string) (bool, string) {
			return evidence.AnswerOf(t, items, func(id string) bool {
				return id == "ask-"+requestID
			})
		},
	}
	for _, c := range cases {
		t.Run(c.Name, func(t *testing.T) { evidence.Run(t, r, c) })
	}
}
