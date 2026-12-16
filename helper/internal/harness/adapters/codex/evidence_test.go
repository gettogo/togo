package codex

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/adapters/internal/evidence"
)

// Evidence cases (testdata/evidence/cases.json) describe how a send that
// left the helper may or may not show up in Codex's appserver feed —
// the primary source; the hooks feed only draws while it is live. The
// shared runner drives the checks. Codex names approvals by their
// JSON-RPC request id: a serverRequest/resolved record naming it is the
// sealing intake, and the tool item the requestApproval call gated
// carries the agent's own decision (status "failed" is a command that
// ran and lost, still an accept; only the rejection status denies).
func TestEvidenceCases(t *testing.T) {
	cases, err := evidence.Load("testdata/evidence")
	if err != nil {
		t.Fatal(err)
	}
	if len(cases) != 8 {
		t.Fatalf("%d cases, want 3 prompt cases, 4 approval cases and the placeholder", len(cases))
	}
	for _, c := range cases {
		t.Run(c.Name, func(t *testing.T) {
			gated := map[string]string{}
			r := &evidence.Runner{
				Dir: "testdata/evidence",
				New: func(string) harness.Mapper {
					return NewAppServer(harness.Env{SessionID: "s_evidence", Cwd: "/Users/user/proj"})
				},
				Records:  codexRecords(gated),
				RecordID: codexRecordID,
				Approval: codexApproval(gated),
			}
			evidence.Run(t, r, c)
		})
	}
}

// codexRecords cuts the appserver capture by lines and remembers, per
// request id, the tool item a requestApproval record gated; the approval
// reader needs that link because items are keyed by the tool id.
func codexRecords(gated map[string]string) func(harness.Mapper, string, string) []evidence.Rec {
	return func(_ harness.Mapper, _, content string) []evidence.Rec {
		recs := evidence.LineRecords(nil, "", content)
		for _, rec := range recs {
			var m struct {
				ID     json.RawMessage `json:"id"`
				Method string          `json:"method"`
				Params struct {
					ItemID string `json:"itemId"`
				} `json:"params"`
			}
			if json.Unmarshal([]byte(rec.Raw), &m) != nil || !strings.HasSuffix(m.Method, "requestApproval") {
				continue
			}
			gated[strings.TrimSpace(string(m.ID))] = m.Params.ItemID
		}
		return recs
	}
}

// codexRecordID reports what a record names itself by: the item id it
// carries, else a request id (its own, as a server request, or the one
// a resolved record closes), both in the text the feed carries them.
func codexRecordID(raw string) string {
	var m struct {
		ID     json.RawMessage `json:"id"`
		Params struct {
			Item struct {
				ID string `json:"id"`
			} `json:"item"`
			RequestID json.RawMessage `json:"requestId"`
		} `json:"params"`
	}
	if json.Unmarshal([]byte(raw), &m) != nil {
		return ""
	}
	if m.Params.Item.ID != "" {
		return m.Params.Item.ID
	}
	for _, v := range [][]byte{m.Params.RequestID, m.ID} {
		if s := strings.TrimSpace(string(v)); s != "" && s != "null" {
			return s
		}
	}
	return ""
}

// codexApproval reads what became of the request an answer named: the
// tool item it gated, closed with the decision the agent recorded.
func codexApproval(gated map[string]string) func(map[string]harness.Item, string) (bool, string) {
	return func(items map[string]harness.Item, requestID string) (bool, string) {
		x, ok := items[gated[requestID]]
		if !ok || x.Tool == nil {
			return false, ""
		}
		switch x.Tool.State {
		case harness.StateOK, harness.StateFailed:
			return true, "accept"
		case harness.StateDenied:
			return true, "declined"
		default:
			return false, ""
		}
	}
}
