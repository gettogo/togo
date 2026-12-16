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
			// The request-to-tool link may only come from records that
			// stand before the claim mark: an open request, its thread
			// and its item - not from a later record read ahead.
			var n int
			if json.Unmarshal(c.ClaimAfter, &n) != nil {
				t.Fatalf("codex claim marks are record lines; got %s", string(c.ClaimAfter))
			}
			claim := n - 1
			gated := map[string]*codexGate{}
			r := &evidence.Runner{
				Dir: "testdata/evidence",
				New: func(string) harness.Mapper {
					return NewAppServer(harness.Env{SessionID: "s_evidence", Cwd: "/Users/user/proj"})
				},
				Records:  codexRecords(gated, claim),
				RecordID: codexRecordID,
				Approval: codexApproval(gated),
			}
			evidence.Run(t, r, c)
		})
	}
}

// codexGate is a request as it stood open at the claim mark: the call it
// held, named by thread, turn and item. elsewhere is set when that item
// completes under another thread or turn, which then says nothing about
// this request.
type codexGate struct {
	thread, turn, item string
	elsewhere          bool
}

// codexRecords cuts the capture into lines and notes the requests open at
// the mark. A request made after it, also one that uses the same number
// again, changes nothing.
func codexRecords(gated map[string]*codexGate, claim int) func(harness.Mapper, string, string) []evidence.Rec {
	return func(_ harness.Mapper, _, content string) []evidence.Rec {
		recs := evidence.LineRecords(nil, "", content)
		for i, rec := range recs {
			var m struct {
				ID     json.RawMessage `json:"id"`
				Method string          `json:"method"`
				Params struct {
					ThreadID  string          `json:"threadId"`
					TurnID    string          `json:"turnId"`
					ItemID    string          `json:"itemId"`
					RequestID json.RawMessage `json:"requestId"`
					Item      struct {
						ID string `json:"id"`
					} `json:"item"`
				} `json:"params"`
			}
			if json.Unmarshal([]byte(rec.Raw), &m) != nil {
				continue
			}
			switch {
			case strings.HasSuffix(m.Method, "requestApproval") && i <= claim:
				gated[strings.TrimSpace(string(m.ID))] = &codexGate{thread: m.Params.ThreadID, turn: m.Params.TurnID, item: m.Params.ItemID}
			case m.Method == "serverRequest/resolved" && i <= claim:
				delete(gated, strings.TrimSpace(string(m.Params.RequestID)))
			case m.Method == "item/completed" && i > claim:
				for _, g := range gated {
					if g.item == m.Params.Item.ID && (g.thread != m.Params.ThreadID || g.turn != m.Params.TurnID) {
						g.elsewhere = true
					}
				}
			}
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

// codexApproval reads what became of the request an answer named: the call
// it held, completed or declined.
func codexApproval(gated map[string]*codexGate) func(map[string]harness.Item, string) (bool, string) {
	return func(items map[string]harness.Item, requestID string) (bool, string) {
		g := gated[requestID]
		if g == nil || g.elsewhere {
			return false, ""
		}
		x, ok := items[g.item]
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
