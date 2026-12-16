package copilot

import (
	"encoding/json"
	"testing"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/adapters/hookstyle"
	"github.com/gettogo/togo/helper/internal/harness/adapters/internal/evidence"
	"github.com/gettogo/togo/helper/internal/harness/source"
)

// Evidence cases (testdata/evidence/cases.json) describe how a send that
// left the helper may or may not show up for Copilot CLI: its chat and its
// approvals come from the hooks `togo hook copilot <event>` appends, since
// the per-session log the adapter reads holds only assistant messages
// (copilot.go:3-8). Claim marks, proofs and sealing records are therefore
// record lines; the hook payloads name a session but no per-record id.
// Copilot answers a permission request in the hook process itself, and the
// session log's permission.completed records are never read, so no
// mapper-visible record names a request or a choice and the approval row
// is the unsupported placeholder: the runner needs no answer reader.
func TestEvidenceCases(t *testing.T) {
	cases, err := evidence.Load("testdata/evidence")
	if err != nil {
		t.Fatal(err)
	}
	if len(cases) != 4 {
		t.Fatalf("%d cases, want 3 prompt cases and the approval placeholder", len(cases))
	}
	d, ok := hookstyle.For("copilot")
	if !ok {
		t.Fatal("no copilot dialect")
	}
	f, ok := harness.LookupMapper(MapperHooks)
	if !ok {
		t.Fatal("no mapper")
	}
	// A home of its own: no reader looks at the machine's agent folders.
	home := t.TempDir()
	r := &evidence.Runner{
		Dir: "testdata/evidence",
		New: func(string) harness.Mapper {
			return f(harness.Env{Vars: map[string]string{source.VarHome: home}})
		},
		Records: func(_ harness.Mapper, _, content string) []evidence.Rec {
			var out []evidence.Rec
			for _, line := range evidence.SplitLines(content) {
				var c struct {
					Event   string          `json:"event"`
					Payload json.RawMessage `json:"payload"`
				}
				if json.Unmarshal([]byte(line), &c) != nil || c.Event == "" {
					continue
				}
				_, norm, err := hookstyle.Normalize(d, c.Event, c.Payload)
				if err != nil {
					t.Fatalf("line %.60q: %v", line, err)
				}
				out = append(out, evidence.Rec{Raw: line, Payloads: [][]byte{norm}})
			}
			return out
		},
		RecordID: func(string) string { return "" },
	}
	for _, c := range cases {
		t.Run(c.Name, func(t *testing.T) {
			// Copilot's hook mapper only draws events of a session it
			// has seen start hooks for, so sealing is judged on the
			// case's own replay: the record seals when the mapper draws
			// it as a user item.
			evidence.Run(t, r, c)
		})
	}
}
