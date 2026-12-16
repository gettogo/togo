package opencode

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/adapters/internal/evidence"
)

// Evidence cases (testdata/evidence/cases.json) describe how a send that
// left the helper may or may not show up in OpenCode 2.x's event stream
// and messages route. The shared runner drives the checks; this file
// only says how the two feeds cut into records (SSE lines; the route's
// newest-first answer replayed reversed through the same session.message
// wrapping the live feed would give it) and how a permission request's
// answer reads back.
func TestEvidenceCases(t *testing.T) {
	cases, err := evidence.Load("testdata/evidence")
	if err != nil {
		t.Fatal(err)
	}
	if len(cases) != 7 {
		t.Fatalf("%d cases, want 3 prompt cases and 4 approval cases", len(cases))
	}
	conv := ""
	r := &evidence.Runner{
		Dir: "testdata/evidence",
		New: func(string) harness.Mapper { return NewEvents2(harness.Env{Cwd: "/Users/user/proj"}) },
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
			for id, x := range items {
				if strings.HasPrefix(id, requestID+"~") && x.Question != nil {
					for _, v := range x.Question.Answered {
						if len(v) > 0 {
							return true, v[0]
						}
					}
					return false, ""
				}
			}
			return false, ""
		},
	}
	for _, c := range cases {
		t.Run(c.Name, func(t *testing.T) { evidence.Run(t, r, c) })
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
