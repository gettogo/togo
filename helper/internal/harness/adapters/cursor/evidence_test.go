package cursor

import (
	"encoding/json"
	"strconv"
	"testing"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/adapters/hookstyle"
	"github.com/gettogo/togo/helper/internal/harness/adapters/internal/evidence"
	"github.com/gettogo/togo/helper/internal/harness/source"
)

// Evidence cases (testdata/evidence/cases.json) describe how a send that
// left the helper may or may not show up in Cursor's hook stream. Each
// file is replayed through the adapter's mapper line by line, the way
// `togo hook cursor` feeds it. The hook records carry no entry ids of
// their own, so every mark is a 1-based record line. Cursor records no
// answer of its own either - the permission dialog is answered on the
// terminal - so the request a send answers is the tool call it names, and
// the row's closure is the nearest observable the mapper has: the row
// closing OK says the call ran (it was allowed), closing failed says it
// was denied, and a row still open (or closed around an interrupted turn)
// says no answer ever landed.
func TestEvidenceCases(t *testing.T) {
	cases, err := evidence.Load("testdata/evidence")
	if err != nil {
		t.Fatal(err)
	}
	if len(cases) != 7 {
		t.Fatalf("%d cases, want 3 prompt cases and 4 approval cases", len(cases))
	}
	d, ok := hookstyle.For("cursor")
	if !ok {
		t.Fatal("no cursor hook dialect")
	}
	factory, ok := harness.LookupMapper(MapperHooks)
	if !ok {
		t.Fatal("no cursor mapper")
	}
	// A home of its own: no reader looks at the machine's agent folders.
	home := t.TempDir()
	evidenceEnv := func(session string) harness.Env {
		return harness.Env{SessionID: session, Vars: map[string]string{source.VarHome: home}}
	}
	// The hook line as the mapper reads it: {"event", "payload"}, renamed
	// and reshaped by the dialect before mapping.
	evidenceNorm := func(line string) json.RawMessage {
		var c struct {
			Event   string          `json:"event"`
			Payload json.RawMessage `json:"payload"`
		}
		if err := json.Unmarshal([]byte(line), &c); err != nil || c.Event == "" {
			t.Fatalf("record %q: %v", line, err)
		}
		_, norm, err := hookstyle.Normalize(d, c.Event, c.Payload)
		if err != nil {
			t.Fatalf("record %q: %v", line, err)
		}
		return norm
	}
	// Each case gets its own session id so the draw registry never sees
	// one of them as live.
	n := 0
	r := &evidence.Runner{
		Dir: "testdata/evidence",
		New: func(string) harness.Mapper {
			n++
			return factory(evidenceEnv("ev-case-" + strconv.Itoa(n)))
		},
		Records: func(_ harness.Mapper, _, content string) []evidence.Rec {
			var out []evidence.Rec
			for _, line := range evidence.SplitLines(content) {
				out = append(out, evidence.Rec{Raw: line, Payloads: [][]byte{evidenceNorm(line)}})
			}
			return out
		},
		// Hook records carry no entry ids, so every mark is a 1-based
		// record line.
		RecordID: func(string) string { return "" },
		// Cursor's approval request is a tool call, and its row closes
		// once: OK after a PostToolUse (the call ran, so it was allowed),
		// failed after a PostToolUseFailure (denied). A row still
		// running, or closed around an interrupted turn, was never
		// answered. One state per row, so no record can disagree.
		Approval: func(items map[string]harness.Item, requestID string) (bool, string) {
			x, ok := items[requestID]
			if !ok || x.Tool == nil {
				return false, ""
			}
			switch x.Tool.State {
			case harness.StateOK:
				return true, "allow"
			case harness.StateFailed:
				return true, "deny"
			default:
				return false, ""
			}
		},
		// A record seals a window only when the mapper draws it as a
		// later prompt intake: replay the line through a fresh mapper
		// and look for a user item.
	}
	for _, c := range cases {
		t.Run(c.Name, func(t *testing.T) {
			evidence.Run(t, r, c)
		})
	}
}
