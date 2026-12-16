package cline

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/adapters/internal/evidence"
	"github.com/gettogo/togo/helper/internal/harness/source"
)

// TestEvidenceCases feeds every send-delivery scenario under
// testdata/evidence through the real mapper: the shared runner locates
// the claim mark, counts matching intakes after it, reads what became of
// the request an answer names, and checks the outcome the records imply
// is the outcome cases.json claims.
func TestEvidenceCases(t *testing.T) {
	cases, err := evidence.Load("testdata/evidence")
	if err != nil {
		t.Fatal(err)
	}
	if len(cases) != 7 {
		t.Fatalf("%d cases, want 7: three prompt cases and four approval cases", len(cases))
	}
	r := &evidence.Runner{
		Dir: "testdata/evidence",
		New: func(name string) harness.Mapper {
			return evidenceMapper(t, name)
		},
		Records:  evidenceRecords,
		RecordID: func(raw string) string { return evidence.FieldID("id", raw) },
		Approval: func(items map[string]harness.Item, requestID string) (bool, string) {
			return evidence.AnswerOf(t, items, func(id string) bool { return id == requestID })
		},
	}
	for _, c := range cases {
		t.Run(c.Name, func(t *testing.T) {
			evidence.Run(t, r, c)
		})
	}
}

// evidenceMapper returns a messages mapper locked to the session of the
// case file, resumed the way a `cline --id <id>` pane is: the document
// then maps as its own session from its first rewrite.
func evidenceMapper(t *testing.T, name string) harness.Mapper {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata/evidence", name))
	if err != nil {
		t.Fatal(err)
	}
	sid := evidence.FieldID("sessionId", string(b))
	if sid == "" {
		t.Fatalf("%s: no sessionId to follow", name)
	}
	return newMessages(harness.Env{
		Cwd:  "/Users/user/proj",
		Argv: []string{"--id", sid},
		Vars: map[string]string{source.VarHome: t.TempDir()},
	})
}

// evidenceRecords cuts the messages document the way Cline rewrites it:
// one record per message, where the mapper receives the whole document
// up to that message, so every item first appears at its own record.
func evidenceRecords(_ harness.Mapper, _, content string) []evidence.Rec {
	var d struct {
		UpdatedAt string            `json:"updated_at"`
		Agent     string            `json:"agent"`
		SessionID string            `json:"sessionId"`
		Messages  []json.RawMessage `json:"messages"`
	}
	if json.Unmarshal([]byte(content), &d) != nil {
		return nil
	}
	type prefixDoc struct {
		Version   int               `json:"version"`
		UpdatedAt string            `json:"updated_at"`
		Agent     string            `json:"agent"`
		SessionID string            `json:"sessionId"`
		Messages  []json.RawMessage `json:"messages"`
	}
	out := make([]evidence.Rec, 0, len(d.Messages))
	for i, msg := range d.Messages {
		pre, err := json.Marshal(prefixDoc{1, d.UpdatedAt, d.Agent, d.SessionID, d.Messages[:i+1]})
		if err != nil {
			continue // the messages are already valid JSON; only the cut could fail
		}
		out = append(out, evidence.Rec{Raw: string(msg), Payloads: [][]byte{pre}})
	}
	return out
}
