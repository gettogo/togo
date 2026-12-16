package pisession

import (
	"testing"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/adapters/internal/evidence"
)

// Evidence cases (testdata/evidence/cases.json) describe how a send that
// left the helper may or may not show up in Pi's session log; the shared
// evidence runner feeds each case, locates the claim mark, counts
// matching intakes after it and checks the implied outcome, so a wrong
// example fails. Pi records no approvals, so its approval row is the
// unsupported placeholder and the runner needs no answer reader.
func TestEvidenceCases(t *testing.T) {
	cases, err := evidence.Load("testdata/evidence")
	if err != nil {
		t.Fatal(err)
	}
	if len(cases) != 4 {
		t.Fatalf("%d cases, want 3 prompt cases and the approval placeholder", len(cases))
	}
	r := &evidence.Runner{
		Dir:      "testdata/evidence",
		New:      func(string) harness.Mapper { return New("pi.session", harness.Env{Cwd: "/Users/user/proj"}) },
		Records:  evidence.LineRecords,
		RecordID: func(raw string) string { return evidence.FieldID("id", raw) },
	}
	for _, c := range cases {
		t.Run(c.Name, func(t *testing.T) { evidence.Run(t, r, c) })
	}
}
