package droid

import (
	"encoding/json"
	"testing"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/adapters/hookstyle"
	"github.com/gettogo/togo/helper/internal/harness/adapters/internal/evidence"
	"github.com/gettogo/togo/helper/internal/harness/source"
)

// Evidence cases (testdata/evidence/cases.json) describe how a send that
// left the helper may or may not show up for Droid: its TUI has no attach
// protocol, so the only records are the Claude-shaped hooks
// `togo hook droid <event>` appends, and no transcript feed draws the chat
// (droid.go:4-6). Claim marks, proofs and sealing records are therefore
// record lines; the payloads name a session but no per-record id. Droid
// answers approvals on screen - the permission box is read off the pane and
// answered by the screen_answer action - and no hook carries the answer, so
// its approval row is the unsupported placeholder and the runner needs no
// answer reader.
func TestEvidenceCases(t *testing.T) {
	cases, err := evidence.Load("testdata/evidence")
	if err != nil {
		t.Fatal(err)
	}
	if len(cases) != 4 {
		t.Fatalf("%d cases, want 3 prompt cases and the approval placeholder", len(cases))
	}
	d, ok := hookstyle.For("droid")
	if !ok {
		t.Fatal("no droid dialect")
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
			// Droid's hook mapper only draws events of a session it has
			// seen start hooks for, so sealing is judged on the case's
			// own replay: the record seals when the mapper draws it as
			// a user item.
			evidence.Run(t, r, c)
		})
	}
}
