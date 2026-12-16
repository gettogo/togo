package kilo

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/adapters/internal/evidence"
	"github.com/gettogo/togo/helper/internal/harness/adapters/opencode"
)

// Evidence cases (testdata/evidence/cases.json) carry the send-delivery
// scenarios for Kilo Code. Kilo is an OpenCode fork serving the same
// event stream and message route (kilo/kilo.go:18 registers the
// opencode.events mapper; TestSameRoutesAsOpenCode pins the adapter
// file's sources and actions against OpenCode's), so the material
// follows OpenCode's captured evidence with remapped ids and the same
// two feeds: SSE event lines, and the message route's newest-first
// answer replayed reversed through the session.message wrapping the
// history read applies. Kilo records no approvals of its own beyond
// OpenCode's permission events, which the shared runner reads here.
func TestEvidenceCases(t *testing.T) {
	cases, err := evidence.Load("testdata/evidence")
	if err != nil {
		t.Fatal(err)
	}
	if len(cases) != 7 {
		t.Fatalf("%d cases, want 3 prompt cases and 4 approval cases", len(cases))
	}
	for _, c := range cases {
		t.Run(c.Name, func(t *testing.T) {
			// Per case, so results never depend on which case ran first.
			conv := ""
			r := &evidence.Runner{
				Dir: "testdata/evidence",
				New: func(string) harness.Mapper { return opencode.NewEvents2(harness.Env{Cwd: "/Users/user/proj"}) },
				Records: func(m harness.Mapper, file, content string) []evidence.Rec {
					if strings.HasSuffix(file, ".sse") {
						if conv == "" {
							conv = evidenceConversation(content)
						}
						return evidence.SSERecords(m, file, content)
					}
					var page struct {
						Data []json.RawMessage `json:"data"`
					}
					if err := json.Unmarshal([]byte(content), &page); err != nil {
						t.Fatal(err)
					}
					rec := evidence.Rec{Raw: content}
					for i := len(page.Data) - 1; i >= 0; i-- {
						wrapped, err := json.Marshal(map[string]any{"type": "session.message", "conversation": conv, "data": page.Data[i]})
						if err != nil {
							t.Fatal(err)
						}
						rec.Payloads = append(rec.Payloads, wrapped)
					}
					return []evidence.Rec{rec}
				},
				RecordID: func(raw string) string { return evidence.FieldID("id", raw) },
				Approval: func(items map[string]harness.Item, requestID string) (bool, string) {
					return evidence.AnswerOf(t, items, func(id string) bool {
						return strings.HasPrefix(id, requestID+"~")
					})
				},
			}
			evidence.Run(t, r, c)
		})
	}
}

// evidenceConversation gives the session id the event stream carries;
// the feed tags loaded past messages with it.
func evidenceConversation(content string) string {
	for _, line := range evidence.SplitLines(content) {
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		var ev struct {
			Data struct {
				SessionID string `json:"sessionID"`
			} `json:"data"`
		}
		if json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &ev) == nil && ev.Data.SessionID != "" {
			return ev.Data.SessionID
		}
	}
	return ""
}
